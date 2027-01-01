# P7 仪表助手 · 源码（v2.25.50）

小鹏 P7 车机 App + 仪表端守护进程。本包是 v2.25.50 的完整源码，对应 APK：`P7仪表助手-2.25.50.apk`（versionCode 315）。

> 版本号唯一来源是 `carpad/AndroidManifest.xml`；本标题随每次发版同步更新。

---

## 一、这两个程序分别干什么

| 目录 | 语言 | 跑在哪 | 作用 |
|---|---|---|---|
| `carpad/` | Java（无 Gradle，aapt2 + javac + d8 直接打） | 车机 Android | 读车况/媒体信息，通过 HTTP 长连接把电压/歌词/盲区/红绿灯等运行态数据推给仪表内存（部署升级仍走 FTP）；充电资源部署；托管 shell UID 的常驻数据代理（carprobe） |
| `instrument/` | Go（交叉编译到 linux/arm） | 仪表 i.MX6（Linux 3.0.35） | 直接写 fb1 前景层，画胎压/歌词/盲区/导航/红绿灯/充电页文字；本地读 ECluster D-Bus 做弹窗避让；提供 :9003 长连接（ext 只进内存、状态经同一条流回推） |

两边通过 **车机发起的 HTTP 长连接（172.20.1.40:9003）**、**仪表侧 FTP（172.20.1.40:2221，root/空密码，chroot 在 /data）** 和 **30510 管理通道**交换数据。

运行态数据（电压/导航/日夜/歌词/盲区/红绿灯和仪表状态）优先走长连接，只走内存、不落盘；FTP 只剩部署、升级、诊断，以及长连接不可用时的兜底。见第四节第 11、12 条。

---

## 二、构建

### 1. 一键构建（推荐）

```bash
sh build-all.sh
# 产物：dist/P7仪表助手-原生版.apk
#       dist/仪表端/{p7assist,p7assistctl,p7boot.sh,p7watch.sh,install-autostart.sh,uninstall-autostart.sh}
```

地图硬解助手 `instrument/hw/p7maphw` 已预编译随仓库提供，`build-all.sh` 直接把它
`go:embed` 进 `p7assist`（不需要 Zig）。改动 `instrument/hw/p7maphw.c` 后按
`instrument/hw/README.md` 重建并提交二进制。

脚本按主机自动选择打包方式，并在动手前检查 JDK / Android SDK 等前置条件：

| 主机 `uname -s` | 打包脚本 | 签名 |
|---|---|---|
| `Darwin` | `carpad/build-mac.sh` | `tools/testkey` |
| `MINGW*` / `MSYS*` / `CYGWIN*` | `carpad/build.sh` | `tools/testkey` |
| 其他（含 Linux） | 不自动分派，会给出手动两步的命令 | — |

流程：主机运行 `go test ./...` 后，由打包脚本交叉编译 `linux/arm` 到构建暂存目录，将新二进制和自启脚本打进 APK，核对版本与哈希，通过后生成两端产物。不改动 Git 跟踪的 `carpad/assets/`。

### 2. 只打车机 APK

**Windows**（调用 `aapt2.exe`/`d8.bat`）：

```bash
cd carpad
sh build.sh
# 产物：../dist/P7仪表助手-原生版.apk
```

依赖同级的 `../tools/`：

```
tools/jdk/<jdk-17>/bin/{java,javac,keytool}
tools/bt/<build-tools>/    aapt2.exe d8.bat zipalign.exe apksigner.bat
tools/plat/<platform>/android.jar
tools/testkey/{testkey.pk8,testkey.x509.pem}   # AOSP testkey，车机信任
```

**macOS**：

```bash
cd carpad
sh build-mac.sh
# 产物：../dist/P7仪表助手-原生版.apk
```

流程与 `build.sh` 相同，工具路径无 `.exe` 后缀、JDK 走 `Contents/Home`。两者签名都使用 `tools/testkey`（AOSP testkey）；Windows 即使生成了 `carpad/p7.keystore`，签名也不使用它。SDK 默认取 `~/Library/Android/sdk`，可用 `ANDROID_SDK_ROOT` 覆盖。

两条脚本产出的文件名都是 `P7仪表助手-原生版.apk`；对外发布时重命名为 `P7仪表助手_v<版本>.apk`（与本文标题、首段一致）。`dist/` 目录由脚本自动创建。

版本号唯一来源是 `carpad/AndroidManifest.xml` 的 `android:versionName/versionCode`。两个APK脚本均先用 `tools/build_version.py` 快照manifest并强制重新编译仪表（需 Go 1.23.4，可用 GO 指定编译器），通过 `-X main.appVersion` 注入同一versionName。AAPT2只读该快照，不再保留fallback版本参数。打包覆盖旧预编译p7assist及旧脚本，签名前后都核对APK版本和内嵌仪表hash，验证通过才替换dist成品；任一步失败停止，不回退打包旧资产。仪表固定使用已有随包 ARM 二进制的 Go 1.23.4 工具链，并禁用自动工具链切换；升级 Go 前须另行验证目标内核兼容性。这不是实车兼容验证。此变化不会自动修改版本号。

### 3. 只编仪表端二进制

从仓库根目录执行：

```bash
python3 tools/build_version.py prepare --out /tmp/p7-instrument-build
```

仪表产物为 `/tmp/p7-instrument-build/instrument/p7assist`，版本来自同目录manifest快照。
不必也不应手动复制到tracked `carpad/assets`：两个APK打包入口都会重新构建并覆盖打包中的旧仪表资产。

`instrument/` 的纯逻辑测试可在主机执行；直接原始 `go build` 只适合开发，
发布构建必须经过统一helper注入版本。

### 版本构建回归
从仓库根目录执行 `python3 -m unittest discover -s tools/tests -v`。
长连接客户端（`IcLink`）的主机回归：`sh tests/run-link-tests.sh`（真 HTTP fake，覆盖收发/断流重连/停止后不复用旧状态）。
测试使用fake Go/AAPT2验证构建协议与旧asset拒绝，不等于真实Android/ARM构建。
直接执行原始 `go build` 会报告 `dev-unversioned`，不是发布版本；
不要手动复制这种二进制或旧tracked assets进行发版。版本匹配仍由现有
`checkClusterVersion` 的versionName相等判断决定：与APK版本不等时驻车触发上传，
成功采用同版本新构建后停止重复推送。这里没有改动FTP升级安全机制。

---

## 三、充电动画：为什么用"本地播放器"而不是推帧

这是本版最大的改动，也是踩了很多坑换来的。

### 早期方案（已废弃）：车机逐帧推 JPEG

车机把动画拆帧，每帧走一次 FTP 推到仪表 `/data/p7assist/charge.frm`，仪表解码 + 缩放 + 写屏。

实测拆解：

| 环节 | 实测 |
|---|---|
| FTP 传一帧 14KB | 30~37ms |
| 仪表 JPEG 解码 960×360 | 20~34ms |
| 缩放 + 转 RGB565 | 18~28ms |
| 写屏 2.76MB | 7~46ms |

一帧 90ms 起步 → **上限 11fps**，怎么优化传输都没用。

### 现方案：帧包一次性传到仪表，本地播放

```
车机（不再参与）          仪表
                          p7videoplay（静态 ARM，2.5MB）
charge.pack ──FTP──▶        ├ 解码线程：JPEG → RGB888，双缓冲
（100 帧 960×360）          ├ 渲染线程：960×360 → 1920×720（2×）
                            ├ 文字层线程：轮询 chgoverlay.jpg，灰度当 alpha
                            └ 写屏线程：pwrite 2.76MB 到 fb1
                          p7assist daemon
                            ├ 充电时完全不碰 fb1（只每秒生成文字层）
                            └ 负责启动/停止播放器、异常恢复
```

实测 `fps=10.0 dec=13.7ms ren=16.4ms wri=6.8ms`，链路完全够用。

### 帧率与撕裂（重要）

仪表 fb1 是**单缓冲 2,764,800B**，`FBIOPAN_DISPLAY` 返回 EINVAL，写整帧时 IPU 正在扫描同一块内存 → **必然出现撕裂/闪屏**，这是硬件限制。

撕裂次数 ≈ 帧率 × 写屏耗时占单帧时长的比例：

| 帧率 | 单帧时长 | 写屏占比 | 每秒撕裂机会 |
|---|---|---|---|
| 24fps | 41.7ms | 17~43% | 4~10 次 |
| 12fps | 83.3ms | 8~22% | 1~2.6 次 |
| **10fps（当前默认）** | 100ms | 7~9% | 约 1 次 |

所以默认 **10fps**。想彻底消除撕裂，需要 fb0 三缓冲 + `FBIOPAN_DISPLAY` 翻页（对端 v1.0.41-flip 已实测 29.99fps 零丢帧），但要在**开机时**（ECluster 启动前）把 fb0 扩成 3 块再伪装回 1 块，属于高风险改动，本版未做。

帧率可以在车机上现场改：`/data/p7assist/videofps`（8~30），或 App 里「充电模式 · 测试版 → 播放器 → 8/10/12/15/20/24」。

### 帧数与时长

`charge.pack` 是 P7VP 格式（`"P7VP"` + 保留 4B + count/w/h/fps（小端 int32）+ 每帧 `len+JPEG`）。

当前 **100 帧 / 10fps / 10 秒一轮**。注意帧率和帧数要一起看：193 帧按 10fps 播要 19.3 秒，会明显拖慢。

---

## 四、几个必须知道的实现细节

1. **文字层只有左上 760×540 生效**（`p7videoplay` 的 overlay 硬限制）。
   所以标题/公里/剩余时间/数值/底行都压在这个范围内，底行最多到 y=534；数据块用 `chargeVyOff = 80` 下移做垂直居中。
   警示条原本按 1920 居中（`x=750`），在 overlay 里只剩一条边——已改成左对齐、宽度上限 700。

2. **播放器退出会破坏 fb1 的 overlay 注册**。
   它会把 `mode` 写回 `240x320`、`virtual_size` 写回 `240,960`；之后几何"看起来正常"，`ensureMode()` 会直接返回，
   但合成通道已经没注册——**像素在写、屏幕不显示**。必须 `setMode()`（强制）重新注册，见 `daemon.go` 的 `recoverFG()`。

3. **播放器动过 fb1 就必须重开色键**。
   它把色键关成"不透明整层"，如果 daemon 不重开（纯黑=透明），我们的黑色会变成不透明黑把原厂仪表面整个盖住。
   用 `videoTouched` 标志兜住：只要播放器跑过，退出时一律 `setMode + openFB + setFGAttrs + layerOn + clearAll`。

4. **热升级会留僵尸**。
   升级走 `syscall.Exec`（pid 不变、镜像替换），上一代等播放器的 goroutine 消失，播放器退出后没人 `waitpid`。
   启动时用 `reapZombies()`（`Wait4(WNOHANG)`）回收。

5. **视频模式的进入/退出要"进快出慢 + 会话冷却"**。
   控制视频模式的 `chg.on` 用的是 `chgOnDebounce`（`charge.go`），**非对称**：进 2 轮（≈2s）、出 10 轮（≈10s），且双路 DBus 都读不到时保持上次值，不推断成"未充电"。
   原因：误退一次要付 `stopVideo + recoverFG` 近 6 秒渲染阻塞 + `clearAll` 黑闪，误保持只是画面多留几秒，代价不对称。
   另外 `videoMode` 是跨轮持久的会话状态（`videoOn` + 5s 冷却），不是每帧重算的临时布尔量；视频模式下 `daemon.go` 显式不调用 `applyOn`，绝不碰 fb1，避免关层分支把播放器画面抹掉。
   `tAnim`（overlay 警示条轮播）在视频模式的 `continue` 之前单独推进，播放期间不会冻结。

6. **电压不能取数组第一个元素**。
   `get_host_echarge_voltage` 返回 `[1, 210.8]`，第一个是标志位，真值在第二个。旧代码取 `[0]` 拿到 1，被阈值挡掉 →
   电压、功率整列显示 `--`。现在遍历取最大值。另外 `get_host_echarge_power` 方法在固件里**不存在**，功率只能 V×A 算。

7. **车机 App 会自动把仪表二进制刷回自己 assets 里的版本**。
   `PushService.checkClusterVersion()` 比对 `status.version` 与 APK 的 `versionName`，不一致就推一次。
   所以两边版本号必须完全相同，否则会无限重推。

8. **fb1 是 16bpp，颜色必须按 565 取码并抖动，不能直接用 8bit 值**。
   fb0 是 32bpp（stride 7680），fb1 是 RGB565（stride 3840）——同一块区域跨两个精度不同的平面。
   两个坑都在 `rgb565.go` 里解决：

   - **取码用最近邻，不能截断**。显示端把码值展开回 8bit 是 MSB 复制（`code<<3|code>>2`，抓帧回读同规则）。
     写 `v>>3` 等于一路向下取整，且 R/B 丢 3bit、G 只丢 2bit，误差单向偏负且三通道不等：
     实机把歌词卡片铺成原厂底色时测到 **R−7 G0 B−3**，观感是夜间整块发暗、白天发绿。
   - **平缓渐变要抖动**。夜间底图横向渐变只有 11 级振幅，而 5bit 的 R/B 步长就是 8 级，
     整条渐变只落在两个码值上，交界处是 8 级台阶（屏幕上表现为"波纹"）。
     用 8×8 Bayer 按残差比例把像素拆到相邻两码值，空间平均回到原色；残差为 0 的平坦区不抖，不出颗粒。

   改完实测：卡片与原厂底图 8px 窗口平均偏差从 ±4 级降到 **≤0.8 级**。

9. **本地 adb 首次授权只弹一次框**。
    adb 协议里 `AUTH(3)` 是"我有新钥匙，请决定信不信"，只能上报一次。
    `AdbClient.connect()` 先用签名试；签名被拒才上报公钥触发「允许 USB 调试」弹框。
    用户点允许后，adbd 会在**同一条连接**上再发一帧 TOKEN 要求重签（证明持有私钥），
    这帧必须回 `AUTH(2)` 签名——若又回 `AUTH(3)`，车机框架会当成新的密钥请求再弹一次框。
    判定状态因此是"公钥是否已上报"，不是"这是第几帧 TOKEN"。
    公钥上报有 60s 进程级冷却（点「取消」后重连不重复弹框），点「重新授权」会清掉冷却。
    等待期间不重发公钥心跳；EOF 立即标记死连接并抛错重连，不再空转到超时。

   包名是 `com.xiaopeng.clusterassist`。2.14–2.19.5 为厂商相机白名单曾用
   `com.xiaopeng.qa.camera`，影像功能移除后已改回。两者不是同一个应用：从 2.19.5
   升级需要新装并重新配置，装好后请手动卸载 `com.xiaopeng.qa.camera`：否则两个常驻推送服务会同时运行，
   且旧版的版本自检会把仪表二进制刷回 2.19.5（只比 versionName 是否相等，不比较大小）。

10. **「彻底清理」和「卸载」不是一回事**。
    「卸载并还原仪表」只保证「进程停 + 目录删 + 自启去掉」；「彻底清理」在此之上补四件事，全部来自真机踩坑：
    - 先 `p7assistctl stop` 优雅停，再校验 fb1 是否全零（`dd` 与 `/dev/zero` 比 md5）；`kill -9` 时 daemon 的 `restore()` 不执行，
      前景层最后一帧会一直留在屏上；
    - 删 `/data/p7assist` 走「同分区 `mv` → `sync` → `rm -rf`」，rename 是原子操作，进程还在写日志时也不会留下半个目录；
    - `rc.local` 原子替换（临时名 → `sync` → `mv -f`），还原源按优先级取：设备上的原厂备份 → **APK 内置副本**
      （`assets/rc.local.factory`，193 B，md5 `bb38dcb1…`）→ 第一份不含自启行的备份）；并清掉 `/etc/rc.d` 里累积的 `rc.local.bak.*`；
      内置副本是必须的：`install-autostart.sh` 每次开机都先 `cp` 再 `grep`，RTC 不走时时间戳撞名会把设备上唯一那份原厂备份覆盖掉；
      任何退出路径都以 `remount,ro` 收尾（`trap` + 成功路径内联双保险）；
    - 车机侧清 `/data/local/tmp`（保留 `adbkey`/`.studio`/`bin.mt.plus`/`shizuku`/`dalvik-cache` 白名单）与 `Download` 里的测试包
      （只留最新一个 `P7ClusterAssist_*.apk` 作回滚）。
    实现上脚本就是 `carpad/assets/full-cleanup.sh`，App 用 FTP 传到 `/data/.p7cleanup/` 再执行——**必须放在 `p7assist/` 之外**，
    否则会把自己删掉；30510 只发一条 `setsid sh … &` 短命令（实车上这条通道常在半路断），结论写 `/data/.p7cleanup/result.txt`，
    由 App **经 30510 直接 `cat` 读取**（FTP 的 `SIZE` 在这台仪表上不可靠、控制连接半死时 `get` 会卡到超时，所以 FTP 只作兜底），
    不依赖启动命令的回包。

---

11. **运行态数据走 HTTP 长连接，不再定时写 eMMC**（#48）。

    原来的通路是「车机定时写文件、仪表轮询 mtime」：`ext.json` 每推一次就在 eMMC 上写 `.new` 再 `rename`（歌词换行 ≤400ms、盲区变化即刻），
    `status.json` 更是固定 2 秒一次、一天约 4.3 万次写。这两类数据只有几 KB、只对"当前这一刻"有意义，不需要持久化语义。

    现在仪表起一个 HTTP 服务（默认 `:9003`），车机主动连上来：

    | 端点 | 方向 | 语义 |
    |---|---|---|
    | `POST /v1/ext` | 车机 → 仪表 | 完整 ext 快照（字段与 `ext.json` 相同），只进内存；超 64KB 回 413、坏 JSON 回 400 |
    | `GET /v1/status` | 车机 → 仪表 | NDJSON 流，一行一帧、2 秒一帧；连接存活即"车机在位"（允许多条并存） |

    - **ext 的时效仍是 `ext.ttlMs`**，只是起点从"文件 mtime"换成"仪表收到时刻"；超过 TTL 只保留日夜。
    - **长连接数据不新鲜时自动回落 `ext.json`**：车机 POST 失败会退回 FTP，仪表不能抱着内存里的旧数据不放。
    - **状态在线时 `status.json` 停止写盘**，状态流断开后下一拍恢复写；`Deploy.statusRaw()` 在长连接新鲜（8 秒内）时直接取内存帧。
    - **兼容**：新 APK + 旧仪表 → 连不上退回 FTP；旧 APK + 新仪表 → 没有客户端，读写文件的行为与改动前一致。
      `config.json` 的 `link.enable` 缺段按"开"处理，否则用户不点一次设置就永远连不上。
    - **端口**：9003 是这条长连接，30510 是管理通道；监听无鉴权，与 FTP（root/空密码）同一信任域，只能改显示数据。

12. **车机侧数据统一走一个常驻代理（carprobe）**（#54 / #55，代理本体见 `tools/carprobe`）。

    电压/车内温度/高精度胎压原来走一次性 `p7volt.Probe`：每个样本 fork 一个 ART 运行时，**实测 0.95 秒墙钟、0.14 秒 CPU**，只能 10 秒取一次。
    现在 App 在车机上以 shell UID 拉起一个常驻采集代理（CarProperty 直读、1 Hz、只监听 `127.0.0.1:17666`）：
    实测 29 项属性 **0.2% 单核**、环回快照 **1~5 ms**、值实时。导航和红绿灯也搬了进去——
    代理另开两条 daemon 线程，红绿灯盯「红绿灯领航」的日志文件（按偏移只读新增、留 32KB），
    导航跑一个常驻 `logcat` 子进程（留 400 行），分别用行协议 `tl` / `nav` 取文本。

    - **节拍**：慢循环自适应——代理在线 **1 秒**一轮，代理不在才回到 10 秒（要起 0.95s 的一次性探针）；
      导航 **500ms**、红绿灯 **250ms**。内容没变时 `doPush` 内部去重，不会每秒都发。
    - **回落**：代理不可用（未授权、被 kill、jar 缺失）时，电压/温度/胎压回落到一次性探针，导航/红绿灯回落到原来的 adb 读取。
    - **生命周期**：代理挂在一 App 的一条**长命 shell 流**上（一次性 shell 一关闭 adbd 会把子进程带走）；
      代理用 `createFile` 写 pid，启动前必须清残留 `agent.pid`。目录 `/data/local/tmp/p7-carprobe-app`。
    - **盲区仍走 p7bsd 常驻探针**（100ms、SystemProperties），没有并入这个代理：CarProperty 的 BSD 更新率还没验证，搬过去可能更慢。


13. **原厂弹窗避让、卡片跟随、导航卡左右、歌词滚动**（#57 / #65）。

    这些都在仪表端完成，车机只下发开关，不新增 adb logcat 流：

    - **弹窗避让**：`popup.go` 用 ECluster D-Bus 的 `host_icm_osdshow` / `host_icm_wheel_key` / `host_icm_sync_signal` /
      `host_sws_rmute_button` / `host_icm_bluetooth_phone` / `host_egear_n_remind` / `host_bcm_door` / `host_vcu_current_gearlev` /
      `host_eradar_display_state` / `host_mcu_eautopilot_tips_id` / `host_mcu_eacc_cc_light` 判定左右侧；
      `popup_dbus.go` 订阅 PropertiesChanged，并每 500ms 轮询雷达/车门/档位/tips/ACC 灯兜底「只改值不发事件」的路径。
      事件窗口 2.5s（按键/OSD）、1.5s（切卡）、3.2s（ACC 灯 6→4）；车门/雷达/N 档/菜单/来电是锁存。
      **R 档纯倒车不隐藏、P 档不因开门/雷达隐藏**；总线 5s 无成功读数自动清锁存（fail-open）。
      按侧只收起同侧歌词卡/导航卡，胎压/底部数据行/红绿灯不参与。
      画浮动卡前会再取一次弹窗状态，OSD/按键若刚好在画胎压/底部数据期间出现，本帧就避让；
      静音键 `host_sws_rmute_button` 比 `host_icm_osdshow` 早约 30ms，先按右侧预避让。
    - **原厂卡片跟随**：仪表端直接读本机 `persist.hmi.left_card` / `persist.hmi.right_card`
      （`/usr/bin/getprop`，500ms 超时），按 0=地图、1=音乐、2=车况、3=能耗、4=里程 认卡位，
      5 是渲染态按未知处理。**严格门控**：只有原厂选中 0 才画导航卡、选中 1 才画音乐卡，
      对应内容放到对应卡位；没选中、读不到、或选中车况/能耗/里程时整卡不画，不拿另一张卡或配置补位。
      两侧都是地图/音乐时分别用 `navLeft` / `lyricLeft` 做平局选择。
      `/data/property/persist.hmi.*` 的 inotify 写入事件是主路径，属性落盘后立即重读；
      切卡键 1081–1084、`host_icm_sync_signal`、`host_icm_allcard_refrsh` 变化再触发补读
      （先立即读，再 60ms×6 补读，覆盖按键早于落盘）；平时 1s 兜底。
      **选中不等于可见**：`Card.Visible` 在 Kanzi 内，遮挡仍只按弹窗事件避让；胎压报警灯暂不参与（2.22.13 撤掉，左侧可正常显示）。
    - **导航卡左右**：实际侧别严格由原厂地图卡决定，两张卡整组镜像到左侧（x 106/409）或右侧（x 1311/1614）；
      只有两侧都选中地图时才用 `config.json` 的 `navLeft` 决定放哪侧（默认右）；App 里已移除这个开关。
    - **底部数据行（4 项）**：`config.json` 的 `bottom` 数组固定 4 槽，可选总里程/启动后里程/时间/平均车速/平均能耗（kWh）/电量/续航/车外温度；
      车机 App「显示内容 → 底部数据行」用 8 个开关选择，最多同时勾选 4 项；选几项都按车模中心居中。
      总里程/电量/续航/车外温度来自 carprobe 常驻代理经 ext 下发，
      无数据时显示 `--`；旧配置缺 `bottom` 时回退原 `trip` 开关。
    - **歌词音乐卡**（默认）：底部左/右 490×220 卡位（左 x110–600 / 右 x1310–1800，y450–670），
      歌名·歌手 30px 放屏幕顶部（y145，避开原厂播放条那一行）+ 三行歌词（基线 515/571/627，行距 56，当前行 42px、上下行 34px）；
      字体支持 80%~130% 等比缩放（`lyricCardScale`，App「歌词设置 → 歌词大小」）；
      缩放时歌词区**上边缘固定在 y455**（与原厂封面→进度条间距对齐），只向下长。
      关闭「歌词滚动」时当前行不跑马灯，先缩字号（当前行最低 72%）显示最大字数，仍放不下再省略；
      开启滚动时才跑马灯。关闭底部音乐卡后，自定义位置固定走老版静态块（歌名 + 当前行 + 下一行）。
      没有 LRC 时也画卡并显示「暂时没有歌词」，不再整块消失。卡位**严格跟原厂音乐卡侧**；
      没选中音乐卡（车况/能耗/里程/未知）整卡隐藏，不按导航对面或默认侧补位；
      两侧都选中音乐时用 `lyricLeft` 决定；同侧弹窗时音乐卡收起。
      **胎压报警灯暂不参与避让**：2.22.13 先撤掉「灯亮隐藏左侧」规则，避免低胎压时左侧完全无法显示；后续单独评估。
    - **音乐卡背景**：与 main 的歌词卡同一套——`bgmap.go` 从原厂底图按屏幕坐标逐点取色 + 565 抖动，
      不压暗、不提亮、不加描边，实车上与底图逐点一致（完全融入周边环境，看不出卡片边界）；
      取不到底图色值表时才退回固定色 `#DFE3EB` / `#191A1F`。
    - **歌词滚动**：`lyric_roll.go` 维护「上一行/当前行/下一行」三行窗口；前进一行时 220ms 上滑，
      字号/颜色同步过渡；跳行/回退/换歌直接切换。当前行超宽时先停 600ms，再按 40px/s 跑马灯（行尾留 48px 循环）。
    - **旧版模式**：关掉「底部音乐卡」回到左上角可拖拽歌词块；「歌词位置」页只对旧版模式生效。
    - **诊断**：`status.json` 新增 `popupL` / `popupR` / `popupMsL` / `popupMsR` / `popupWhy` / `navLeft` / `lyricScroll`。
      `navShown` / `lyricShown` 是本帧**实际画出来**的导航卡/音乐卡（不是配置位），配合 `navLeft` / `lyricSide`
      可以直接确认「显示了哪几张卡、各在哪一侧」；`navSelected` / `musicSelected` 是原厂是否选中了对应卡，
      `lyricSide` 在没选中音乐时为 `none`；充电让出/视频模式/屏幕关闭时两者恒为 false。
      `cardL` / `cardR` 是原厂左右卡原始值（-1=读不到），`cardKnown` 表示两侧是否都读到，
      `cardAgeMs` 是最近一次读取的年龄；`navLeft` / `lyricSide` 是换算后的实际侧别。
      `config.json` 的 `features.popupHide`、`features.lyricScroll`、`features.lyricCard`、顶层 `navLeft` / `lyricLeft` 缺失时按默认（开/开/开/右/左）处理。
14. **充电页的数据采集**。

    - 分两层：**轻探针**每 1 秒读 4 个状态量（MCU 充电状态、枪状态、桩状态、电流），喂「充电让出」与「充电页接管」两套状态机；
      **整页采集**（约 30 次，含电池温度、故障标志、续航等）30 秒一次对账，状态翻转（开充/充满/插拔枪）或事件唤醒时立即补一次。
    - 电流/电压/SOC/续航/剩余时间/已充时长不依赖轮询：ECluster 的 `PropertiesChanged` 一到就写快照，页面按事件频率刷新；
      未充电时 DBus 的 `[0,100]` 占位读数不采信，功率按 U×I 重算。
    - 判定规则只有一份 `chargeRaw`：MCU 状态 1/2、枪状态 2 任一命中即充电中，电流仅在两条状态量都读不到时兜底。
    - 实测充电相关 D-Bus：空闲约 4 次/秒、充电中约 5 次/秒；`hud.log` 每 60 秒打一行 `充电采样: … 轻探针 N 次、整页 M 次`。
    - `applySignal` 同时处理挡位/车速/盲区的事件（属性名是下划线风格、值是 `(ii?x)` 结构，取第 3 项）；盲区仍只在 `bsdSrc="bus"` 时采信。

15. **设置页分类与昼夜响应（v2.25.2）**。

    - 按「用户要完成的事」分五个 tab：**概览**（状态/投放/快捷入口）、**显示**（胎压、底部、细调）、
      **内容**（导航开关、歌词/音乐卡、红绿灯）、**充电**、**系统**（连接/权限/诊断/日志/维护）。
    - 内容整体下移 `WindowInsets` 的状态栏高度，返回按钮不再被状态栏盖住。
    - App 昼夜切换改为监听 `Settings.Secure "ui_night_mode"` + 5s 兜底轮询（原 30s），
      手动「配色模式」也会立即重建，不再等半分钟。
    - 设置页的「实车仪表截图」占位改成 `InstrumentPreview` 线框示意：按当前开关画车模、左右卡、
      四轮胎压（紧贴车模左右，前/后轴）、底栏、海拔/功率条、盲区弧线的大致位置，可点「刷新示意」。

16. **仪表 TSR 限速数据（v2.25.2）**。

    - 仪表 daemon 采 `get_host_espeed_limit`（兜底 `get_host_eind_trs_speed`，护栏 10–200），
      `status.json` 增加 `lim`（km/h，0=无）；这就是原厂仪表限速牌的数据源。

17. **歌词三条来源（v2.25.6）**。

    - ① 主通道 `XuiMedia`：`ServiceManager("XuiServiceManager")` → `transact(1)`（token `IXUIService` + `"mediacenter"`）
      → `IMediaCenter` binder，`19` 当前媒体（歌名/歌手）、`53` 歌词（只认 `type=="lrc"`）、
      `20` 进度（`[当前秒, 总时长秒]`，950ms 外推平滑）、`18` 播放状态；独立线程 400ms 采样，15s 有数据算在线。
    - ② 备用 `MediaSession`：原有 `lyricInfo` JSON 里的 `lyricContent`（需要通知使用权）。
    - ③ 备用 B `LyricsRepo`：前两条都拿不到 LRC 时按歌名+歌手联网搜网易云（`search/get/web` → `song/lyric`），
      关键词去括号后缀/副标题、按歌手+歌名命中加分、伴奏/cover/原唱/remix 减分、最多试 5 首；
      成功缓存内存，失败 30 秒退避，同曲不并发。
    - LRC 解析会丢弃 `//` 注释行和「作词/作曲/编曲/制作人/原唱…」这类制作信息行。

18. **在线更新（GitHub Releases，v2.25.12）**。

    - 入口：系统 → 在线更新（page 24）。检查 `api.github.com/repos/zgaiss/p7-8295-assistant/releases?per_page=10`，
      按时间倒序找第一个带 `.apk` 资产的 Release（无 APK 的旧版跳过），与当前 versionName 按点分数字比较。
    - 发布约定：正式版本打 tag `v<versionName>`，Release 上传资产 `P7仪表助手-<versionName>.apk`（即 dist 包）。
    - 下载到 `files/update/P7A_<ver>.apk`（私有目录），完成后校验：包名 `com.xiaopeng.clusterassist`、
      versionCode 高于当前、签名与当前一致；通过后经 `UpdateProvider`（content:// 只读，FLAG_GRANT_READ_URI_PERMISSION）
      拉起系统安装器，安装按钮由用户点。Manifest 增 `REQUEST_INSTALL_PACKAGES` 权限与 provider 声明。
    - 仪表端更新沿用既有机制：APK 内嵌 `assets/p7assist`，装完打开 App 版本自检自动推送或点「一键部署」。
    - 维护者发布：合并 PR 后 `sh build-all.sh` → `python tools/release.py`（读 Manifest 版本，建 `tag v<版本>` 的 Release 并上传 `P7仪表助手-<版本>.apk`，需要 GITHUB_TOKEN）；手工在网页建 Release 也必须 tag `v<版本>` + 上传同名 APK。**不传 APK 的 Release 客户端会跳过**；完整约定见 AGENTS.md 第 13 节。

19. **地图卡片整块重绘（实验，v2.25.14）**。

    - 开关：App 内容 →「导航信息」下方「地图卡片整块重绘」（默认关，开启前弹免责声明与警告，取消则开关拨回）。
    - 生效条件：开关开 + 原厂右侧卡片选中「地图」（`persist.hmi.right_card=0`）+ 非充电页/倒挡/息屏；
      右卡切到别的卡或读不到时自动回退原厂画面（不改任何原厂设置）。
    - 地图帧源：仪表本地 `/dev/shm/carservice/ECluster` 环形缓冲（0x008 seq / 0x010 ringSize / 0x014 w；
      数据环从 BASE=868 开始；记录头 16B：`[u1][u2=0xaaaa0003][u3=0x4170a61d][u4=负载长]`，u1=u4+12；
      u3 为 660×660 JPEG 小地图——文档正文写的 0x416fa61d 是笔误）。后台 60ms 轮询、解码后
      Y 双线性 + CbCr 最近邻等比 cover 缩放到 (1235,0)-(1920,720)（685×720），打包 RGB565
      （黑地板防色键、0→1）。
    - 原厂 UI 直通：顶条警示（y<60）、右下状态条（电量/续航/时间，y 655~715）、转向提示卡
      （x 1370~1740, y 66~170）从 fb0 抠亮像素（亮度阈值 30/40/28）叠回原位——位置样式 100% 原厂，
      WLTP/NEDC 切换、时间、警示灯自动跟随原厂。
    - `ecmap` 打开重试（v2.25.25）：daemon 常比 ECluster/carservice 先启动，`/dev/shm/carservice/ECluster` 还没建出来；旧实现打不开就直接 `return`，整个开机周期地图重绘不可用（实车冷启动踩到）。现在打不开每 2s 重试（日志 30s 节流），读失败（文件被重建）也关闭重开。
    - `ecmap` 打开重试（v2.25.25）：daemon 常比 ECluster/carservice 先启动，`/dev/shm/carservice/ECluster` 还没建出来；旧实现打不开就直接 `return`，整个开机周期地图重绘不可用（实车冷启动踩到）。现在打不开每 2s 重试（日志 30s 节流），读失败（文件被重建）也关闭重开。
    - 合成：新帧/刚开启时把 mapDst 并入 blit 区，用**一次 blit** 完成「透明写地图底 + UI 写画布内容」
      的合成（不能先 blitMapBase 铺底再叠 UI：两步之间屏幕会闪一帧只有地图，实车踩过）；关闭/回退时
      透明像素回写 0 透出原厂 fb0。我们自己的组件（导航卡/动态续航/海拔/底部行等）照常画在最上层。
    - blitWithMap 行缓冲单次写（v2.25.26）：原来同一行分两遍直接写 fb1（先整行铺底、再逐像素盖 UI），
      扫描线撞上中间态时该行 UI 短暂缺失 → 细微横线闪（只在地图重绘开启时、昼夜都有）；
      改为每行先在 `mapRowBuf` 里拼完底+UI 再一次性 copy 进 fb1。
    - blitWithMap 行缓冲单次写（v2.25.26）：原来同一行分两遍直接写 fb1（先整行铺底、再逐像素盖 UI），
      扫描线撞上中间态时该行 UI 短暂缺失 → 细微横线闪（只在地图重绘开启时、昼夜都有）；
      改为每行先在 `mapRowBuf` 里拼完底+UI 再一次性 copy 进 fb1。
    - 成品帧工厂 + 上屏纯贴图（v2.25.27）：
      - 后台工厂（`ecMapLoop`）解码后直接做左缘羽化（`featherMapPix`，独立 fb0 只读映射），
        产出 685×720×2 ≈ 0.94MB/帧的成品 565 帧；主循环上屏不再逐像素算羽化。
      - 成品帧队列 `mapQueueCap=3` / `mapQueueDelay=1`（缓冲 1 帧≈滞后 280ms；0=即时、2≈560ms）。
      - 地图区上屏 `blitMapReady`：按行成品帧 memcpy + 只在当前脏区 nd 内叠 UI，单遍写 fb1；
        左半屏与地图区按 `mapSplitX=1234` 分域做行级差异，左侧数字刷新不再重扫整行 1920px。
      - `ecMapActive`：只有开关开 + 右卡地图 + 非充电页/倒挡时才解码，不显示地图时不再白占一个核。
    - 修复 tile 脏区残留（v2.25.29）：`canvas.beginFrame` 清掉上一帧绘制区后误把
      `tiles` 位图也清空，被清区域不进入本帧行级 diff → 上屏侧跳过这些行，导致关掉
      性能监控后性能窗残留、挂 D 档后 P 档胎压残留。现在区分「本帧比较集 tiles（清除区
      ∪ 绘制区）」与「本帧绘制区 drawnTiles（下帧清除用）」，并把 markDirty 的 tile
      标记向外多扩 1 个 tile / 1 行兜住字体抗锯齿等 1~2px 越界写入。
    - 修动态续航断数据桥后闪烁（v2.25.50）：
      - `expireExt` 不再清 `socOK`：SOC 主来源是仪表本地总线 socdisp（collectSlow 每 2s
        刷新），车机 ext 只是兜底。此前 watchExt 每 50ms 调 expireExt 把 socOK 清零、
        2s 后本地才补回 → 动态续航在可用/不可用之间抖动（每 2s 闪一下）。
      - 车机 avg100 过期仍清 → 仍会正常回退仪表平均能耗。
    - 动态续航能耗数据源两档切换（v2.25.49）：
      - 「更多显示 → 动态续航」新增一行两档滑块：仪表平均能耗（默认，本地总线）
        / 车机近百公里平均能耗（PowerCenter getConsumptionAverage_100，与车控
        「车辆 → 能耗曲线」同源，实测 13.846 = 界面 13.8）。
      - 车机 App 后台用 DexClassLoader 加载系统 PowerCenter APK 反射取数，
        经长连接 `ext.avg100` 推给仪表；`features.dynCar100` 选中时 `calcDynRange`
        用 avg100 当分母，车机数据缺失/超时（adb 或数据桥掉）自动退回仪表平均能耗。
      - 「更多显示」页实时显示车机当前近百公里平均能耗。
      - PowerCenterManager 只有这一档近 100km 接口（近 2.5/20km 无对外接口，仍不可得）。
    - 车内温度标签区分来源（v2.25.49）：
      - 车机 CarProperty 真实车内温度（ext.cabin）读不到、退回仪表 DBus 空调设定
        温度（host-eac-temp-value）时，左下角标签由「车内」改显示「空调」；
        状态流 `status.json` 增加 `cabinSrc`（car/ac）、`avg100`（车机近百公里平均能耗）。
      - cjk.ttf 字表补「空调」两字（gen_cjk.py LABELS）。
    - 歌词来源显示（v2.25.48）：
      - App「音乐与歌词」页「歌词设置」顶部新增「当前歌词来源」实时显示：
        原车 XUI（IMediaCenter）/ 原车 MediaSession（lyricInfo）/ 网易云在线，
        无歌词或轮询未运行时显示「暂无」；`LyricSource.source` 记录最近一次
        poll 实际选中的通道（`XUI → MediaSession → 网易云` 降级），页面 1.5s 刷新。
    - 歌词取数优先级修正（v2.25.47）：
      - 原逻辑：XUI 有歌名/无 LRC 时 applyXui 直接去网易云搜，跳过原车 MediaSession
        的 lyricInfo → 原车其实有歌词却用了联网结果。
      - 现在：① XUI 的 LRC →（空时）② MediaSession lyricInfo；两路原车都没有歌词
        才 ③ 网易云搜索（LyricsRepo）。XUI 无内容时保持用 MediaSession 元数据。
    - 圆角模式卡片「描边改渐隐」（v2.25.46）：
      - 去掉卡片 1px 描边，改为卡片边缘向内 12px 的 Bayer 抖动透明渐隐
        （mapCardFade，贴边全透 → 向内全保留）；内缩 8px/四角 R=40 不变，
        非圆角模式不动。
    - 圆角模式地图卡片化（v2.25.45）：
      - 圆角模式下地图整体内缩 8px（mapCardInset），四边露出原厂 fb0 底图；
        四角圆角 R=40（cornerMaskR），卡片内缘 1px 立体描边（夜亮灰/昼深灰，
        4×4 超采样抗锯齿）；经 mapblit cardRow 整行处理。
      - 非圆角模式不动（仍铺满、112px Bayer 抖动渐隐）。
    - 回退左缘渐隐到 2.25.42 样式（v2.25.44）：
      - 32px 平滑 alpha 渐隐观感不好，回退：圆角模式无渐隐（左缘硬切 + R=40 圆角），
        非圆角模式恢复 112px Bayer 抖动渐隐；其它（圆角、四角遮罩、色调修复）不变。
    - 地图左缘改「窄平滑 alpha 渐隐」+ 圆角（v2.25.43）：
      - mapFeatherW 112→32，featherRow 改为真 alpha 混色（地图色×k + 当前 fb0×(1-k)，
        smoothstep，直读 fb0 32bit），不再用 Bayer 抖动点阵；
      - 两种模式统一渐隐：四角圆角遮罩开 = 左上/左下 R=40 圆角（圆弧覆盖率乘进 k，
        平滑抗锯齿）+ 渐隐；关闭 = 无圆角只渐隐。
    - 圆角模式下取消地图左缘渐隐（v2.25.42）：
      - 开启「四角圆角遮罩」时 featherRow 不做左缘 112px Bayer 渐隐（地图左缘直接
        硬切），只保留左上/左下圆角裁剪（圆角外透明）；关闭圆角遮罩仍恢复原渐隐。
    - 地图左上/左下圆角跟随仪表圆角开关（v2.25.41）：
      - 四角圆角遮罩开启时，重绘地图左侧两角按同曲率（cornerMaskR=40）裁圆角：
        `featherRow` 在渐隐基础上对圆角外像素写透明（4×4 子采样 + Bayer 抖动
        抗锯齿），圆角内仍按原羽化渐隐；关闭开关恢复原样式。
      - 透传开关：`paintFrame` 每帧把 `features.cornerMask()` 写入 `mapCornerMask`。
    - 地图白天色调修正（v2.25.40）：
      - 根因：VPU 解 JPEG 输出 full-range YUV（0..255），G2D 的 YUV→RGB 按 BT.601
        limited-range（16..235）换算，等于把对比度拉满——白天浅色地图整体发白、
        高光溢出，浅色路网/底色细节丢失（与原厂 fb0 对比明显）。
      - helper G2D 前增加 `nv12_full_to_limited`：查表 Y'=16+Y*219/255、
        C'=128+(C-128)*224/255 把 NV12 压回 limited 范围，G2D 转换后还原 JPEG
        原始色调；代价约 650KB LUT 遍历（~数 ms，地图刷新节流 150ms 足够）。
    - 四角 R 角遮罩（v2.25.39）：
      - 新增 `corners.go` `paintCornerMask`（paintFrame 最后调用）：屏幕四角圆角半径
        40px（按实车照片估），圆角外涂近黑 (0,0,8)（pack565=0x0001，避开 fb1 色键 0），
        边缘 4×4 超采样抗锯齿（预乘 alpha，blit 与地图底/fb0 混色）。夜间黑底无痕、
        白天浅底呈现车内屏幕边框圆角，黑白两种模式都适配。
      - 开关：App「显示 → 显示细调 → 四角 R 角」新增「四角圆角遮罩」，默认打开；
        仪表 `features.cornerMask`（缺失按开），旧配置兼容。
      - 开关：App「显示 → 显示细调 → 四角 R 角」新增「四角圆角遮罩」，默认打开；
        仪表 `features.cornerMask`（缺失按开），旧配置兼容。
    - 转向卡+蓝色车道块居中 + 导航卡跟随重绘地图小车模（v2.25.38）：
      - 导航转向卡（1386..1723/77..166）与下方蓝色车道指引块（1503..1606/168..223）
        实测中心 1554.5，相对重绘地图中心 1577.5 偏左 23px：两个直通区都加 dx=+23
        一起水平居中；蓝块区新增 bluePick 只抠蓝色块本体（逐行取蓝像素范围含块内
        白箭头），旁边地图文字/图标不跟着平移。
      - 转向卡区下界 170→167（卡片实物底边到 166）：否则原位会把蓝块顶部两行再抠
        出来、右移后留残影。
      - 开地图重绘时底部两张导航卡改以重绘地图中心（自车小车模所在 x=1577.5）为
        对称中心：左卡 1326、右卡 1629（卡宽 200/间隙 103 不变，原厂 1311/1614 的
        对称中心是原厂小车模 1562.5）；关地图重绘保持原厂位置。
    - 还原转向卡原位 + 重绘蓝色车道指引（v2.25.37）：
      - 撤销 2.25.34~36 的转向卡平移/贴顶（还原到原位 1385..1724, 77..169）：
        之前"引导卡挡住蓝色路线"实为其下方蓝色车道指引没被重绘，只露出顶部一点蓝。
      - 新增第 4 个直通区（x 1470..1660, y 164..232）：灰卡区下界 170 只碰到蓝色
        车道块（x 1503..1606, y 168..223）顶部 2 行，所以只看到"一点蓝"；现在整块
        直通（夜间亮度≥28，白箭头也亮）。helper 的直通区 UI_ZONES 3→4（G2D 多拷
        192×68 一区到共享内存），Go 侧 hwUiZ*Bytes / zoffs / strides 同步。
    - 导航转向卡贴顶（v2.25.36）：
      - 转向卡平移 dy=-77：卡片上沿从 y=77 顶格到屏幕最顶（y=0..92），仍水平居中。
      - 顶部 0..60 与原厂顶条直通区重叠：paintMapUi 改为两遍绘制（先画平移区，
        再画原位区）让顶条（红色 P 图标等）盖在卡上；平移 replay 支持贴顶裁剪。
      - 原位区 replay 同样改为只贴非透明前景（a!=0）：之前整块 copy 含 0 会把
        先画的卡片顶部（y<60）抹透明，只剩半张卡。
    - 导航转向卡让位（v2.25.34）：
      - 原厂导航转向卡（灰底引导箭头+距离/路名）原位 (1385..1724, 77..169) 会压住
        蓝色引导路线；直通区 mapUiZones[2] 增加平移偏移 dx=+23 → 抠出的前景改画到
        重绘地图顶部居中（1408..1747, 77..169），原点位不再叠（露出地图路线）。
    - 助手读帧全环回退扫描（v2.25.33）：
      - 修「有概率跟随失败」：导航切换时原厂一次写很大一段（实测 w 一次跳
        ~590K），最新 JPEG 记录头落在 512K 窗口之外 → read_ec_jpeg 16K/64K/512K
        三个窗口全找不到，日志连续 rj=-2 约 6 秒（19:23:56–19:24:05 实测）。
        现在快速窗口失败后按 512K 分段往回扫遍整个环再判定失败；记录长度上限
        收到 200K（超过 256K bitstream 缓冲解不了，留给下一帧）。
    - 透明羽化 + 助手读帧诊断（v2.25.32）：
      - 左缘羽化改为「单纯透明羽化」：去掉把地图色与 fb0 像素按 k 混色的
        「沉浸式」融色，改为 4×4 Bayer 有序抖动在羽化带内按 k 比例写透明色键 0，
        透明像素直接透出底下原厂 fb0 画面（featherRow 不再读 fb0，也不再需要混色）。
      - 助手加诊断日志（每 3s 打印 rj/jlen/same/wpos）与读失败 6s 自动重开
        ECluster 文件；失败日志节流每 2s 一条，便于定位偶发卡旧帧。
    - 地图源轮询修复（v2.25.31）：
      - 撤销 2.25.30 的「原厂画面变了而源停更就退出重绘」逻辑（退导航后原厂仍有
        地图显示，让出原厂太割裂）。
      - 修复硬解助手漏帧/卡旧帧：此前 read_ec_jpeg 只在 w 变化时才读，且
        lastHash/lastLen 在解码开始前就记录——一旦某帧读到半帧或解码失败，同内容
        重试会被当成「已处理」永远跳过（关闭导航后引导路线消失的新帧被吞，屏上卡
        在旧图，直到地图再次有新变化）。现在改为持续轮询环里最新记录、只在整帧
        成功解码并写槽后才记 hash，失败 150ms 后自动重试。
    - 地图羽化实时化（v2.25.30）：
      - 左缘羽化不再烘进成品帧，改为上屏时 `featherRow` 按当前 fb0 实时混色
        （任何重刷都取最新背景，原厂昼夜/画面切换后羽化立即正确）。
      - （2.25.30 曾加 mapOEMWatch：原厂画面变化而源停更 1.2s 就退出重绘回原厂；
        2.25.31 已撤销——退导航后原厂仍有地图，让出原厂太割裂。）
    - 硬件解码链路（v2.25.28）：
      - 新增内嵌助手 `instrument/hw/p7maphw`（freestanding ARM32，动态链接设备自带
        `libvpu.so.4` / `libg2d.so.0.8`）：读 ECluster 最新 Baseline JPEG → VPU 硬解 NV12
        （实测 ~3~5ms/帧）→ G2D 缩放 660×660→685×720 并转 RGB565（~5~7ms）→ 写
        `/dev/shm/p7maphw.shm` 3 槽环形缓冲；p7assist 的 ecmap 硬解循环消费后做左缘羽化
        进原有成品帧队列，助手不可用/失败自动回落软件解码（`ecMapLoopSW`）。
      - 原厂直通 UI（顶条/状态条/转向卡）也改由助手用 G2D 从 fb0 DMA 拷到共享内存
        （避开 CPU 逐字节读 uncached fb0 的 ~50ms/次），Go 后台扫描缓存后主循环只做内存 replay。
      - 画布 tile 脏区：canvas 增加 16px 列脏位图，主循环不再清整个 bbox（清 10~20ms→1ms），
        行级 diff 只比较本帧绘制/清除过的 tile（比较 50ms→约 10ms）。
      - 实测（停车静止、地图重绘开启）：循环 4.7fps → 17~19fps（20fps 节拍上限），
        draw 231ms → ~50ms（清 1~2ms / 画 32~42ms / 上屏 9~16ms），解码不再占 CPU。
    - 左缘透明羽化（v2.25.17）：左缘 112px smoothstep k：输出 = 地图色×k + fb0 同坐标色×(1-k)，
      在 `mapblit_linux.go` 的 `blitWithMap` 里做（v2.25.16 的纯色渐隐观感差，废弃）。
    - 上屏快路径 `blitWithMap`（v2.25.17）：先按行铺底（地图行 memcpy/零行），再只对画布 a>0
      像素覆盖——通用 blit 每像素判 a/inMap 的写法在全屏 1.37M 像素上要 100ms+。
    - 解码限频（v2.25.17）：ECluster JPEG 解码+缩放约每 280ms 一帧（≈2.5fps），每 5s 打一行
      「ecmap: 近 5s 解码 N 帧，平均 Xms/帧」到 hud.log 好观察 CPU 成本。
    - 切卡避让（v2.25.16）：`wakeCardRead` 记录切卡事件时刻，`cardYield` 在 900ms 内让出原厂画面
      （地图/直通 UI 都不画、清地图区），等新卡状态落定再决定是否接管；切到非地图卡则保持让出。


20. **渲染性能优化（v2.25.21）**。

    - 圆角矩形 SDF：内部「距边界 ≥1px」的像素覆盖率恒为 1，跳过 `rrSDF` 直接填色
      （`roundRectInnerX`；圆角比内缩量小时自动回退逐像素）；描边内部环带外（距边界 w+1 以上）
      整段跳过。直边带用线性距离（`rrSDFFast`，无 sqrt），仅四角圆角区算 sqrt。
    - `blendPx` 全不透明快路径（直接覆写 4 字节）；`dither565` 改 64×256 查表。
    - `fillRoundRectBgAA`（歌词/音乐卡底色）：底图静态，整帧插值+抖动表 lazily 展开
      （`bgGrid.fullTable`，frameW×frameH×3 ≈ 4.1MB）；内部像素直接拷字节，边缘仍 SDF 混合。
    - `drawImg` 缩放结果缓存（灯盘图标 200→48px 只算一次）；`drawImgSub` 1:1 贴图直接
      `draw.Draw`（功率条三条素材不再每帧 CatmullRom 缩放，每帧省约 1MB 临时分配）；
      `drawImgArrow` 对 NRGBA 直读 Pix。
    - （v2.25.22 曾试「只有地图底刷新的行只刷地图列」，实车出现左半屏（功率条）异常，
      v2.25.23 已回滚：行级 diff 保持「变化行/地图刷新行都整行全宽刷」。）
    - `ecDecode565` 4:2:0 快路径（v2.25.22）：权重预成 16.16 定点、CbCr 行基/列索引预计算
      （原逐像素闭包+switch+4 次 float64 转换）；其它子采样保留原浮点路径。
    - 主机基准（`instrument/paint_bench_test.go`）：paintFrame 19.8ms → 3.7ms（约 5.3x），
      分配 1MB / 6022 次 → 15KB / 1004 次。等价性回归见 `render_equiv_test.go`。

21. **非 P 档停掉充电相关（v2.25.21）**。

    - `collectChargeLoop`：非 P 档（gear != 4；挡位读不到仍按驻车处理）不做充电采样——
      不跑每秒一次的 DBus 轻探针（`readChargeProbe` 4 个状态量）、不做整页采集；
      离开 P 档时复位去抖/让出状态（`chgOnDeb`/`chgOnLast`/`chgBlind`/`chgS`/`pageOn`），
      回 P 档后重新判定（进 2 轮去抖后恢复充电页）。
    - 充电动画（视频播放器 `wantVideo`）、充电页绘制（`paintFrame`/`paintCharge`）、
      车机帧采集 `pollChgFrame`、整页写屏 `chargeFull`、充电让出 `hold` 全部要求 P 档；
      挂 D/N 时播放器退出（5 秒冷却），回到 P 档充电中自动恢复。

## 五、目录

仓库顶层：

```
README.md          本文
AGENTS.md          协作规则（Issue / PR / README 同步 / 自查，改动前必读）
build-all.sh       一键构建（自动适配 macOS / Windows）：测试 → 暂存目录交叉编译 → 打 APK
carpad/            车机 Android App
instrument/        仪表端 Go 守护进程
tests/             长连接主机回归（IcLink 收发/重连）
tools/             addzip.py、gen_bgmap.py、仪表诊断脚本（icrpc/icrpc_put/probe_card）、carprobe/ 与 testkey/
player/            仪表本地播放器的 Go 版（p7vplay，读 P7LZ 帧包）
.gitattributes     换行符约定：shell/python 强制 LF（CRLF 会让 shebang 变成 `#!/bin/sh\r`）
.gitignore         忽略 dist/、carpad/build/、字体、工具链
```

主要源码：

```
carpad/
  src/com/xiaopeng/clusterassist/
    MainActivity.java      设置界面（含「充电模式 · 测试版」）
    PushService.java       常驻推送：ext（长连接优先）/配置/充电资源；各条轮询节拍
    IcLink.java            车机→仪表 HTTP 长连接（ext POST + 状态流，无 Android 依赖）
    CarProbe.java          常驻车辆数据代理的客户端与生命周期（电压/温度/胎压 + tl/nav 日志）
    Deploy.java            FTP 部署与状态读取（状态优先取长连接）
    ChargeAnim.java        逐帧投屏（仪表缺播放器时的回落通道）
    Ftp.java IcRpc.java IcRelay.java    传输层
  assets/
    p7assist               仪表端二进制（构建后替换）
    p7carprobe.jar         常驻数据代理（源码在 tools/carprobe，构建脚本同目录）
    p7videoplay            视频播放器（第三方，见第七节）
    charge.pack            充电动画帧包（P7VP）
    chargeanm/*.jpg        逐帧投屏兜底帧
    Alibaba-PuHuiTi-Regular.ttf   中文字体
    full-cleanup.sh        彻底清理脚本（传到 /data/.p7cleanup 执行，见第四节第 10 条）
    rc.local.factory       原厂 rc.local 内置副本（193 B，md5 bb38dcb1…，清理时回滚用）
    install-autostart.sh uninstall-autostart.sh   rc.local 自启安装/移除
  res/ AndroidManifest.xml build.sh build-mac.sh

instrument/
  daemon.go        主循环（fb1 绘制、充电让出、视频模式切换）
  videoplay.go     播放器进程管理、僵尸回收、帧率配置
  chgoverlay.go    文字层生成（760×540 灰度 JPEG）
  chargeframe.go   逐帧投屏接收（回落通道）
  chargepage.go    充电页绘制/排版/状态判定
  chargepage_linux.go  充电页运行时采集（依赖 box，仅 Linux）
  chargewarn.go    充电警示文案表
  canvas.go fb.go  framebuffer 与绘制
  rgb565.go        RGB565 最近邻取码与 8×8 Bayer 抖动（见第四节第 7 条）
  link_srv.go      :9003 HTTP 长连接：ext 进内存、状态流回推（见第四节第 11 条）
  popup.go         弹窗避让状态机（纯逻辑，可单测）
  popup_dbus.go    PropertiesChanged 订阅 + 500ms 轮询兜底
  cardstate.go     原厂左右卡 getprop 读取、侧别换算与切卡唤醒（只读）
  cardwatch_linux.go  属性文件 inotify 事件源（Linux）
  lyric_roll.go    歌词三行滚动/换行动画/跑马灯纯计算
  link_logtap 相关：日志搬运在 tools/carprobe 的 LogTap.java（见第 12 条）
  ext.go           车机 ext → snapshot 的字段折算与时效（长连接与文件通道共用）
  bgmap.go         原厂底图色值表取样：歌词卡片底色按屏幕坐标从底图取色
  bgmap_data.go    色值表数据，由 tools/gen_bgmap.py 生成，勿手改
  ...
```

---

## 六、已知限制

- fb1 单缓冲 → 10fps 下仍有约每秒 1 次撕裂，非 bug。
- 充电桩类型（直流/交流）要观察 120 秒会话峰值才下结论，前 2 分钟显示"未判定"。
- `get_host_icm_charging_duration` 返回 `[-1,0,0]`，充电时长不可用。
- 电池温度/充电口温度在部分桩上返回 0 且 `cellOK/portOK=false`。
- 仪表固件升级后属性名/枚举可能变化，需重新标定（App 内「充电数据自检 → 查看充电原始数据」可以导出原始值）。
- **长连接（:9003）与代理（:17666）的兼容边界还没在实车上长跑**。
  主机测试只覆盖协议、内存交接、断流重连和状态门控；`status.json` 在长连接在线时是旧的（这是设计目标），
  离线诊断请读状态流（`curl -N 172.20.1.40:9003/v1/status`）。
- **代理的保活只验证到"进程被 kill 后 20 秒内自愈"**；车机休眠/唤醒、adb 断开、CarService 重启后的长期保活还没有 24 小时数据。
- **弹窗避让的属性名/值域来自 P7ClusterAssist v1.2.294 的 820A/仪表实测**；本车固件的字段是否完全一致仍以 `status.json` 的 `popupWhy` 为准。读不到时 fail-open，不会误隐藏。
- **原厂“选中卡”不等于“可见”**：`persist.hmi.left_card/right_card` 只说明左右卡位选了什么，`Card.Visible` 在 Kanzi 内没有对外接口；音乐/地图是否被空调、音量、低胎压面板挡住不在状态里。助手只按“选中侧”摆位，遮挡只靠弹窗事件避让；胎压报警灯暂不隐藏左侧卡片。
- 歌词跑马灯在超长行上会横向移动；仪表的 20fps 主循环下按 40px/s 走，暂不提供速度/停顿的热调参数。

### 仪表端部署约束（真机踩出来的，别绕）

1. **ftpd 不支持 `SITE CHMOD`**，新建文件一律 `644`，只有**覆盖已存在文件**才保留原权限。
   所以部署新二进制必须走 `p7assist.new` + 热升级（`syscall.Exec` 原地替换，PID 不变），
   **不要 `STOR` 覆盖 `p7assist` 本体** —— 会掉执行位，重启后 `p7boot.sh` 起不来。
   `p7boot.sh` 每次开机自己 `chmod 755`，是唯一能自愈的兜底。
2. **30510 通道在仪表重启窗口期"连得上但零响应"**，不是通道坏了。车机 `adb server` 也会
   卡成 `device offline`，命令根本没发到车上。判断通道死了之前先 `adb kill-server` 重来一遍。
3. 车机 → 仪表链路实测 **11.01 MB/s（92 Mbps）**，写屏 **175 MB/s**，JPEG 软解约 **20M 像素/s**，
   `p7assist` 自身已占 50% 单核。这四条是尺寸与编码方式的硬边界，改方案前先拿它们对一遍。

---

## 七、第三方与安全

- `assets/p7videoplay` 是**第三方交付的静态 ARM 播放器**（P7 充电动画投屏方案 v1.0.35 配套），本仓库不包含其源码；
  对应源码在对方交付包的 `source/players/p7videoplay.c`（依赖 zig + libjpeg-turbo 构建）。
- `carpad/p7.keystore` 是**签名私钥**（口令 `p7p7p7`）。外传后别人可以签出同名包覆盖安装，自行决定是否保留。

  > ⚠️ 该私钥目前仍随仓库分发，与 `AGENTS.md` 第 10 节「签名材料不入库」冲突，清理计划见 Issue #3。在清理完成前：**不要用这把私钥签任何要对外分发的包**。注意两个构建脚本签名来源不同——`build.sh`（Windows）复用同目录的 `p7.keystore`，`build-mac.sh` 用的是 `tools/testkey`（AOSP testkey）。

- 充电界面是**非官方功能**，会整屏接管仪表。App 内首次开启有免责声明，请勿用该界面判断能否拔枪/离车，以车机和充电桩为准。

---

## 八、参与开发

动手之前请先读 **[`AGENTS.md`](AGENTS.md)**，那是本仓库的强制协作规则。要点：

1. **先建 Issue**，说清背景、目标、方案要点、影响面、验收标准
2. 从最新 `main` 拉分支（`feat/` `fix/` `chore/` `docs/` `refactor/`）
3. 提 PR，正文写 `Closes #N`
4. 自查自己的 diff，不合理的地方就地修正
5. **同一个 PR 内更新本文档**（构建方式、目录、版本号、行为变化都要同步）

`main` 已开启强制 PR 规则，直接推送会被拒绝：

```
remote: error: GH013: Repository rule violations found for refs/heads/main.
remote: - Changes must be made through a pull request.
```

提交身份必须是 `zgaiss <187540906+zgaiss@users.noreply.github.com>`，不要带入个人或公司邮箱。

---

## 九、仪表端诊断脚本

`tools/` 下的三个脚本用于**只能在仪表上取证**的场景（底图取色、RGB565 偏色、撕裂、帧率），走 30510 管理通道，不需要登录 shell、不需要 root：

| 脚本 | 用途 |
|---|---|
| `icrpc.py` | 下发一条 shell 命令并解码回包（30510 帧头 + protobuf） |
| `icrpc_put.py` | 在其上做 base64 分块上传：本机连不上仪表 FTP，而 30510 只提供 shell、没有文件传输 opcode，传文件只能这么走 |
| `probe_card.sh` | 抓一帧（fb0+fb1 合成）拉回本机，打印歌词卡片矩形内的采样色 |

三个脚本只连 `IC_HOST:IC_PORT`，默认 `127.0.0.1:9000`（即下面的中继端口），脚本里不写仪表地址。

### 1. 先起中继

Mac 直连仪表 30510 会被直接关连接，必须经车机转发。本固件的 `/system/bin/busybox` 不可用（`IcRelay.java` 依赖它，所以 App 里的中继在这台车上是坏的），改用 toybox `nc`——它收到连接后会把后面的 COMMAND 当子进程跑，正好用来做转发：

```bash
adb shell "setsid nc -s 127.0.0.1 -L -p 9000 nc 172.20.1.40 30510 >/dev/null 2>&1 &"
adb forward tcp:9000 tcp:9000
```

`-L` 不能和 `-l` 同用（会报 `No 'L' with 'l'`）；`setsid` + `&` 是为了让监听进程不随 adb shell 退出。

用完立刻收掉，不要把这个入口留在车上：

```bash
adb shell 'P=9000; pkill -f "nc -s 127.0.0.1 -L -p $P"'   # 变量拼接，避免这条命令把自己也匹配掉
adb forward --remove tcp:9000
```

### 2. 用法

```bash
# 只读命令
python3 tools/icrpc.py 'uname -r; ls -l /data/p7assist'

# 上传：先写 .part，md5 校验通过才 mv 落位，热升级不会读到半个二进制
python3 tools/icrpc_put.py dist/p7assist /data/p7assist/p7assist.new

# 抓帧看歌词卡片底色（需要本机 python3 + Pillow，产物在 dist/probe/s.png）
sh tools/probe_card.sh
```

`probe_card.sh` 抓的是合成帧，实测要 ≥8 秒，脚本里留了 9 秒；采样矩形默认取当前歌词位（`x 1263~1821`、`y 459~599`），换版式后用 `CARD_X0/CARD_X1/CARD_Y0/CARD_Y1` 覆盖。夜间实机一次输出：

```
卡片矩形 (1263,459)-(1821,599)  10 点平均 #0C0E11 (L=13.8)
```
