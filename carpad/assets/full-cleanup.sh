#!/bin/sh
# full-cleanup.sh — 仪表端「彻底清理」（在仪表上以 root 身份执行）
#
# 由车机 App 经 FTP 上传到 /data/.p7cleanup/（失败会退到 /data/p7cleanup_tmp/），
# 再用 30510 发一条短命令启动：
#   sh <脚本绝对路径> </dev/null >/dev/null 2>&1 &
# 阶段结果逐行写 <脚本所在目录>/result.txt，末行 CLEANUP_OK / CLEANUP_PARTIAL，
# App 用 FTP 轮询该文件读结论（不走 30510，避免通道堵塞时拿不到结果）。
#
# 硬约束（都是实车踩过的坑）：
#   1. 先杀看门狗 p7watch.sh，再停 daemon——顺序反了会被看门狗拉回来；
#   2. 必须优雅停（p7assistctl stop）——kill -9 时 daemon 的 restore() 不执行，画面残留；
#   3. 删目录走「同分区 mv → sync → rm -rf」——rename 原子，不会留下半个目录；
#   4. 动 rc.local 之前先在 /data 留改前副本，替换走「临时名 → 校验 → mv -f」，
#      且只认 md5 等于原厂值的备份；
#   5. 任何退出路径都把 / 挂回 ro——trap 兜底 + 成功路径内联，双保险；
#   6. 幂等——已清理干净的机器再跑一遍，照样 CLEANUP_OK。

BASE=$(dirname "$0")
case "$BASE" in
    /*) ;;
    *) BASE=/data/.p7cleanup ;;
esac
OUT=$BASE/result.txt
RC=/etc/rc.d/rc.local
BAKP=/etc/rc.d/rc.local.bak.
D=/data/p7assist
FACTORY_MD5=bb38dcb1abdce5a5b330c36ae731e45c
FAILED=0

say() { echo "$1" >> "$OUT"; }
bad() { say "$1"; FAILED=1; }

LOCK=/data/.p7cleanup.lock
LOCKED=0
trap '[ "$LOCKED" = "1" ] && rm -rf /data/.p7cleanup.lock; sync 2>/dev/null; mount -o remount,ro / 2>/dev/null' EXIT
trap 'sync 2>/dev/null; mount -o remount,ro / 2>/dev/null; exit 1' INT TERM

mkdir -p "$BASE" 2>/dev/null
: > "$OUT"

# 并发保护：30510 回包丢失时 App 会重发一次启动命令，两个实例同时改根分区会互相踩
if [ -d "$LOCK" ]; then
    if find "$LOCK" -maxdepth 0 -mmin +5 2>/dev/null | grep -q .; then
        rm -rf "$LOCK"        # 上一轮异常退出留下的旧锁，接管
    else
        say "CLEANUP_BUSY 已有实例在运行，本次跳过"
        exit 0
    fi
fi
mkdir -p "$LOCK" 2>/dev/null && LOCKED=1

# ---------- 1) 停进程 ----------
for p in $(ps | grep 'p7watch.sh' | grep -v grep | awk '{print $1}'); do
    kill -9 "$p" 2>/dev/null
done
say "STEP=watchdog STATUS=OK"

if [ -x "$D/p7assistctl" ]; then
    # ctl 的输出单独落一个文件，别混进 result.txt 的解析
    sh "$D/p7assistctl" stop >> "$BASE/stop.log" 2>&1
else
    [ -n "$(pidof p7assist)" ] && touch "$D/stop" 2>/dev/null
    i=0
    while [ -n "$(pidof p7assist)" ] && [ "$i" -lt 12 ]; do
        sleep 1
        i=$((i + 1))
    done
fi
# 看门狗把 p7assist.old 也算「活着」，这里一并收掉，否则它会把 daemon 再拉起来
for n in p7assist p7assist.old; do
    if [ -n "$(pidof $n)" ]; then
        kill $(pidof $n) 2>/dev/null
        sleep 1
    fi
done
if [ -n "$(pidof p7assist)" ] || [ -n "$(pidof p7assist.old)" ]; then
    bad "STEP=stop STATUS=FAIL 进程未退出"
else
    say "STEP=stop STATUS=OK"
fi

# ---------- 2) 清屏校验（fb1 必须全零，否则补一次 cleanup） ----------
fb_is_clear() {
    vs=$(cat /sys/class/graphics/fb1/virtual_size 2>/dev/null | cut -d, -f2)
    st=$(cat /sys/class/graphics/fb1/stride 2>/dev/null)
    [ -n "$vs" ] && [ -n "$st" ] || return 2
    n=$((st * vs / 4096))
    [ "$n" -gt 0 ] 2>/dev/null || return 2
    a=$(dd if=/dev/fb1 bs=4096 count="$n" 2>/dev/null | md5sum | cut -d' ' -f1)
    b=$(dd if=/dev/zero bs=4096 count="$n" 2>/dev/null | md5sum | cut -d' ' -f1)
    [ -n "$a" ] || return 2
    [ "$a" = "$b" ]
}

if [ ! -e /dev/fb1 ]; then
    say "STEP=fb1 STATUS=SKIP 无 /dev/fb1"
else
    fb_is_clear
    r=$?
    if [ "$r" = "1" ]; then
        [ -x "$D/p7assist" ] && "$D/p7assist" cleanup >/dev/null 2>&1
        sleep 1
        fb_is_clear
        r=$?
    fi
    if [ "$r" = "0" ]; then
        say "STEP=fb1 STATUS=OK"
    elif [ "$r" = "2" ]; then
        bad "STEP=fb1 STATUS=FAIL 读不到 fb1 几何，无法确认已清屏"
    else
        bad "STEP=fb1 STATUS=FAIL 前景层仍有内容，需重启仪表"
    fi
fi

# ---------- 3) 原子删除 /data/p7assist ----------
if [ -d "$D" ]; then
    rm -rf /data/.p7assist.rm 2>/dev/null
    if mv "$D" /data/.p7assist.rm 2>/dev/null; then
        sync
        rm -rf /data/.p7assist.rm 2>/dev/null
        sync
        if [ -d "$D" ]; then
            bad "STEP=remove_dir STATUS=FAIL 目录仍在"
        else
            say "STEP=remove_dir STATUS=OK"
        fi
    else
        bad "STEP=remove_dir STATUS=FAIL rename 失败"
    fi
else
    say "STEP=remove_dir STATUS=SKIP 已不存在"
fi

# ---------- 4) 还原 rc.local ----------
# 改前留底：根分区一旦写坏，这是唯一还能回滚的东西（/data 始终可写）
if cp -f "$RC" /data/rc.local.before-restore 2>/dev/null; then
    say "STEP=rc_backup STATUS=OK $(md5sum /data/rc.local.before-restore | cut -d' ' -f1)"
else
    say "STEP=rc_backup STATUS=WARN 未能留底"
fi

# 只认 md5 等于原厂值的那份备份；退而求其次才用「不含自启行」的第一份
# 还原源优先级：设备上的原厂备份 → APK 内置副本 → 第一份「不含自启行」的备份。
# 内置副本是必需的：install-autostart.sh 每次开机都先 cp 再 grep，RTC 不走时
# 时间戳撞名会把唯一那份 193 B 原厂备份覆盖成含自启行的 259 B 修改版。
BUILTIN=$BASE/rc.local.factory
SRC=""
FIRST=""
for f in "$BAKP"*; do
    [ -f "$f" ] || continue
    grep -q 'p7assist/p7boot.sh' "$f" && continue
    [ -n "$FIRST" ] || FIRST=$f
    if [ "$(md5sum "$f" | cut -d' ' -f1)" = "$FACTORY_MD5" ]; then
        SRC=$f
        break
    fi
done
if [ -z "$SRC" ] && [ -f "$BUILTIN" ] \
   && [ "$(md5sum "$BUILTIN" | cut -d' ' -f1)" = "$FACTORY_MD5" ]; then
    SRC=$BUILTIN
fi
[ -n "$SRC" ] || SRC=$FIRST

if [ -f "$RC" ]; then
    if mount -o remount,rw / 2>/dev/null; then
        rm -f "$RC.new"
        if [ -n "$SRC" ]; then
            want=$(md5sum "$SRC" | cut -d' ' -f1)
            cp -f "$SRC" "$RC.new" 2>/dev/null
            chmod 755 "$RC.new" 2>/dev/null
            sync
            got=$(md5sum "$RC.new" 2>/dev/null | cut -d' ' -f1)
            if [ -n "$want" ] && [ "$got" = "$want" ] && [ -s "$RC.new" ]; then
                if mv -f "$RC.new" "$RC" 2>/dev/null; then
                    sync
                    after=$(md5sum "$RC" 2>/dev/null | cut -d' ' -f1)
                    if [ "$after" = "$want" ]; then
                        if [ "$want" = "$FACTORY_MD5" ]; then
                            if [ "$SRC" = "$BUILTIN" ]; then
                                say "STEP=rc_local STATUS=OK 内置原厂副本"
                            else
                                say "STEP=rc_local STATUS=OK 原厂备份 $(basename "$SRC")"
                            fi
                        else
                            say "STEP=rc_local STATUS=WARN 用非原厂备份还原 $(basename "$SRC") $want"
                        fi
                    else
                        bad "STEP=rc_local STATUS=FAIL 落位后 md5 不符 $after"
                    fi
                else
                    rm -f "$RC.new"
                    bad "STEP=rc_local STATUS=FAIL mv 失败"
                fi
            else
                rm -f "$RC.new"
                bad "STEP=rc_local STATUS=FAIL 备份拷贝校验不符"
            fi
        else
            # 一份备份都没有：就地剔除自启行，但必须「非空且不再含自启行」才允许落位
            if grep -v 'p7assist/p7boot.sh' "$RC" > "$RC.new" 2>/dev/null \
               && [ -s "$RC.new" ] && ! grep -q 'p7assist/p7boot.sh' "$RC.new"; then
                chmod 755 "$RC.new" 2>/dev/null
                sync
                if mv -f "$RC.new" "$RC" 2>/dev/null; then
                    sync
                    say "STEP=rc_local STATUS=WARN 无原厂备份，已按原内容剔除自启行"
                else
                    rm -f "$RC.new"
                    bad "STEP=rc_local STATUS=FAIL mv 失败"
                fi
            else
                rm -f "$RC.new"
                bad "STEP=rc_local STATUS=FAIL 无原厂备份且剔除失败（rc.local 未改动）"
            fi
        fi

        # 冗余备份：只保留挑出来的那份，别让 p7boot.sh 每开机一份无限累积
        if [ -n "$SRC" ]; then
            for f in "$BAKP"*; do
                [ -f "$f" ] || continue
                [ "$f" = "$SRC" ] && continue
                mv -f "$f" /etc/rc.d/.p7rm 2>/dev/null && rm -f /etc/rc.d/.p7rm
            done
        fi
        rm -f /etc/rc.d/rc.local.new /etc/rc.d/.p7rm 2>/dev/null
        sync

        mount -o remount,ro / 2>/dev/null
        if grep -qE ' / [a-z0-9]+ ro' /proc/mounts; then
            say "STEP=remount_ro STATUS=OK"
        else
            bad "STEP=remount_ro STATUS=FAIL 根分区仍在 rw"
        fi
    else
        bad "STEP=rc_local STATUS=FAIL 无法 remount rw"
    fi
else
    say "STEP=rc_local STATUS=SKIP 无 rc.local"
fi

# ---------- 5) /data 上的残留 ----------
for f in /data/rc_drill /data/*.out /data/.*.out /data/*.state /data/.p7assist.rm; do
    [ -e "$f" ] || continue
    rm -rf "$f" 2>/dev/null
done
say "STEP=data_residue STATUS=OK"

# ---------- 6) 结论 ----------
sync
if [ "$FAILED" = "0" ]; then
    say "CLEANUP_OK"
else
    say "CLEANUP_PARTIAL"
fi

# 兜底自清：App 读完 result.txt 会自己删目录；万一 App 被杀或删失败，两分钟后这里兜一下
( sleep 120; rm -rf "$BASE" ) >/dev/null 2>&1 &
