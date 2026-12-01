#!/bin/sh
# full-cleanup.sh — 仪表端「彻底清理」（在仪表上以 root 身份执行）
#
# 调用方式（车机 App 通过 30510 管理通道，只发一条短命令）：
#   sh /data/.p7cleanup/full-cleanup.sh </dev/null >/dev/null 2>&1 &
#
# 阶段结果逐行追加到 /data/.p7cleanup/result.txt，末行是 CLEANUP_OK / CLEANUP_PARTIAL，
# App 用 FTP 轮询这个文件读结论（不走 30510，避免通道堵塞时拿不到结果）。
#
# 实车踩过的坑，逐条固化成硬约束：
#   1. 先杀看门狗 p7watch.sh，再停 daemon——顺序反了会被看门狗拉回来；
#   2. 必须优雅停（p7assistctl stop）——kill -9 时 daemon 的 restore() 不会执行，画面残留在屏上；
#   3. 删目录走「同分区 mv → sync → rm -rf」——rename 是原子操作，不会留下半个目录；
#   4. 替换 rc.local 走「临时名 → sync → mv -f」——不会对外暴露被截断的中间态；
#   5. 任何退出路径都把 / 挂回 ro——trap 兜底 + 成功路径内联，双保险；
#   6. 幂等——已经清理干净的机器再跑一遍，照样返回 CLEANUP_OK。

OUT=/data/.p7cleanup/result.txt
RC=/etc/rc.d/rc.local
BAKP=/etc/rc.d/rc.local.bak.
D=/data/p7assist
FAILED=0

say() { echo "$1" >> "$OUT"; }
bad() { say "$1"; FAILED=1; }

# 兜底：无论从哪个分支退出，根分区都必须是 ro
trap 'sync 2>/dev/null; mount -o remount,ro / 2>/dev/null' EXIT INT TERM

mkdir -p /data/.p7cleanup 2>/dev/null
: > "$OUT"

# ---------- 1) 停进程 ----------
for p in $(ps | grep 'p7watch.sh' | grep -v grep | awk '{print $1}'); do
    kill -9 "$p" 2>/dev/null
done
say "STEP=watchdog STATUS=OK"

if [ -x "$D/p7assistctl" ]; then
    sh "$D/p7assistctl" stop >> "$OUT" 2>&1
else
    [ -n "$(pidof p7assist)" ] && touch "$D/stop" 2>/dev/null
    i=0
    while [ -n "$(pidof p7assist)" ] && [ "$i" -lt 12 ]; do
        sleep 1
        i=$((i + 1))
    done
fi
if [ -n "$(pidof p7assist)" ]; then
    kill $(pidof p7assist) 2>/dev/null
    sleep 1
fi
if [ -n "$(pidof p7assist)" ]; then
    bad "STEP=stop STATUS=FAIL 进程未退出"
else
    say "STEP=stop STATUS=OK"
fi

# ---------- 2) 清屏校验（fb1 必须全零，否则补一次 cleanup） ----------
fb_is_clear() {
    [ -e /dev/fb1 ] || return 0
    vs=$(cat /sys/class/graphics/fb1/virtual_size 2>/dev/null | cut -d, -f2)
    st=$(cat /sys/class/graphics/fb1/stride 2>/dev/null)
    [ -n "$vs" ] && [ -n "$st" ] || return 0
    n=$((st * vs / 4096))
    [ "$n" -gt 0 ] 2>/dev/null || return 0
    a=$(dd if=/dev/fb1 bs=4096 count="$n" 2>/dev/null | md5sum | cut -d' ' -f1)
    b=$(dd if=/dev/zero bs=4096 count="$n" 2>/dev/null | md5sum | cut -d' ' -f1)
    [ -n "$a" ] && [ "$a" = "$b" ]
}

if fb_is_clear; then
    say "STEP=fb1 STATUS=OK"
else
    [ -x "$D/p7assist" ] && "$D/p7assist" cleanup >/dev/null 2>&1
    sleep 1
    if fb_is_clear; then
        say "STEP=fb1 STATUS=OK 已补 cleanup"
    else
        say "STEP=fb1 STATUS=WARN 前景层未清空，需重启仪表"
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

# ---------- 4) 还原 rc.local 并清掉冗余备份 ----------
SRC=""
for f in "$BAKP"*; do
    [ -f "$f" ] || continue
    # 含自启行的是「修改后」的拷贝，不能当原厂备份用
    grep -q 'p7assist/p7boot.sh' "$f" && continue
    SRC="$f"
    break
done

if [ -f "$RC" ]; then
    if mount -o remount,rw / 2>/dev/null; then
        if [ -n "$SRC" ]; then
            want=$(md5sum "$SRC" | cut -d' ' -f1)
            cp -f "$SRC" "$RC.new" 2>/dev/null
            chmod 755 "$RC.new" 2>/dev/null
            sync
            got=$(md5sum "$RC.new" 2>/dev/null | cut -d' ' -f1)
            if [ -n "$want" ] && [ "$got" = "$want" ]; then
                mv -f "$RC.new" "$RC"
                sync
                say "STEP=rc_local STATUS=OK 用原厂备份 $(basename "$SRC")"
            else
                rm -f "$RC.new"
                bad "STEP=rc_local STATUS=FAIL 拷贝校验不符"
            fi
        else
            grep -v 'p7assist/p7boot.sh' "$RC" > "$RC.new" 2>/dev/null
            chmod 755 "$RC.new" 2>/dev/null
            sync
            mv -f "$RC.new" "$RC" 2>/dev/null
            sync
            say "STEP=rc_local STATUS=WARN 无原厂备份，已就地剔除自启行"
        fi

        # 冗余备份：只保留挑出来的那份原厂备份
        for f in "$BAKP"*; do
            [ -f "$f" ] || continue
            [ "$f" = "$SRC" ] && continue
            mv -f "$f" /etc/rc.d/.p7rm 2>/dev/null && rm -f /etc/rc.d/.p7rm
        done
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
for f in /data/rc_drill /data/*.out /data/*.state /data/.p7assist.rm /data/stop.out; do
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
