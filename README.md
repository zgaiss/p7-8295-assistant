# P7 仪表助手 · 源码（v2.21.0 · 打灯影像版）

小鹏 P7 车机 App + 仪表端守护进程。本包是 v2.21.0 的完整源码，对应 APK：`P7仪表助手-原生版.apk`（versionCode 151）。

---

## 一、这两个程序分别干什么

| 目录 | 语言 | 跑在哪 | 作用 |
|---|---|---|---|
| `carpad/` | Java（无 Gradle，aapt2 + javac + d8 直接打） | 车机 Android | 读车况/媒体信息，通过 HTTP 长连接把电压/歌词/盲区/红绿灯等运行态数据推给仪表内存（部署升级仍走 FTP）；充电资源部署；同源打灯影像推到仪表并可选显示车机悬浮窗 |
| `instrument/` | Go（交叉编译到 linux/arm） | 仪表 i.MX6（Linux 3.0.35） | 直接写 fb1 前景层，画胎压/歌词/盲区/导航/红绿灯/充电页文字；接收车机推来的打灯影像并在半屏显示；提供 :9003 长连接（ext 只进内存、状态经同一条流回推） |

两边通过 **车机发起的 HTTP 长连接（172.20.1.40:9003）**、**仪表侧 FTP（172.20.1.40:2221，root/空密码，chroot 在 /data）** 和 **30510 管理通道**交换数据。

运行态数据（电压/导航/日夜/歌词/盲区/红绿灯和仪表状态）优先走长连接，只走内存、不落盘；FTP 只剩部署、升级、诊断，以及长连接不可用时的兜底。见第四节第 12 条。

`tools/carprobe/` 是独立的**开发/调试工具原型**：在车机 shell 身份下常驻一个只读采集进程，
多个客户端共用缓存，避免每请求冷启动 `app_process`。它没有接入 APK 或仪表链路，
因此不会减少当前 App 的盲区/打灯轮询，也不替代上述 FTP/30510 通道。

---

## 二、构建

### 1. 一键构建（推荐）

```bash
sh build-all.sh
# 产物：dist/P7仪表助手-原生版.apk
#       dist/仪表端/{p7assist,p7assistctl,p7boot.sh,p7watch.sh,install-autostart.sh,uninstall-autostart.sh}
```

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
测试使用fake Go/AAPT2验证构建协议与旧asset拒绝，不等于真实Android/ARM构建。
直接执行原始 `go build` 会报告 `dev-unversioned`，不是发布版本；
不要手动复制这种二进制或旧tracked assets进行发版。版本匹配仍由现有
`checkClusterVersion` 的versionName相等判断决定：与APK版本不等时驻车触发上传，
成功采用同版本新构建后停止重复推送。这里没有改动FTP升级安全机制。

### 相机主机回归

从仓库根目录执行 `sh tests/run-camera-tests.sh`（需要 Python 3、JDK）。
测试覆盖相机/悬浮窗仅授权与开启意图、反射参数/返回值、一次性模式快照/还原、倒挡及未知挡位门控、Camera2 延迟回调、同源分发/有界帧邮箱，以及真实悬浮窗类的模拟 WindowManager、撤权/失败/断流/迟到帧生命周期；
同一入口还跑车机↔仪表长连接的 `IcLink` 主机用例（ext POST 载荷、状态行解析、断流重连、主动停止后不再复用旧状态）。Android fake 与本机 HTTP fake 都不是实车 HAL、合成器或仪表链路。

### 开发侧车辆数据代理（#27，实验原型）

#### 构建与离线验证

依赖 Python 3、JDK（Java 8 源码兼容）、Android SDK 的 build-tools/d8 和 android.jar。
SDK 从 `ANDROID_SDK_ROOT` / `ANDROID_HOME` 读取，macOS 默认 `~/Library/Android/sdk`。
从仓库根目录执行：

```sh
sh tools/carprobe/build.sh
python3 -m unittest discover -s tools/carprobe/tests -v
sh tools/carprobe/deploy.sh --help
python3 tools/carprobe/carprobe.py --help
```

产物在已忽略的 `dist/carprobe/carprobe.jar`，只含 dex；不打进 APK、不修改版本或预编译仪表资产。
测试使用主机 Java/假属性源和模拟 adb，不证明车机隐藏 API、SELinux 或 VHAL 的兼容性。

#### 驻车试验流程（需人工选择已授权设备）

部署依赖主机 adb 和目标机的 `setsid`、`app_process`、`android.car.jar`、toybox 的 timeout/nc 及常规 shell 工具。
脚本拒绝非 shell UID 2000（包括 adb root）；已有生命周期锁不会自动清理，异常中断后需先人工检查。
部署脚本只接受显式 `--serial`，不自动搜索、连接设备或操作 adb server。先检查目标设备，
通过 `deploy.sh --serial <序列号> start` 部署并拉起，之后执行同脚本的 `forward` 子命令。
这两个操作仅在人工试验时执行，本轮未在车辆上执行。
默认设备端口和本机 forward 端口均为 17666；`forward` 使用 `--no-rebind`，不会覆盖已有转发。

客户端直连本机 TCP，不读取 HTTP_PROXY 等环境变量。`carprobe.py ping` / `snapshot` / `list` /
`get speed` 各读取一次缓存；`stream --count 10` 读取十条推送（不带 count 持续读取）。
`--port` 和 `--timeout` 可配置，每次连接/读取均有限时，客户端单条 JSON 上限 2MiB。
stream 在采集轮次不变时也每秒推送缓存心跳，以更新诊断年龄并回收断开的客户端；心跳不触发 Binder。
HTTP GET `/snapshot`、`/speed`、`/ping`、
`/list` 也只读取内存；不支持通过 HTTP 修改属性或配置。

`deploy.sh --serial <序列号> status` 仅检查进程；`stop` 发送 TERM 前校验 PID 与进程身份，
不会按裸 PID 杀其它程序。停止后数据端口关闭，已有 adb forward 可由用户按需移除。
部署目录固定为 shell 可写的 `/data/local/tmp/p7-carprobe`，包含 jar、PID、每次启动截断的运行日志和生命周期锁；
启动使用 `setsid` 并重定向 stdin/stdout/stderr，不依赖 adb shell 会话继续存活。
**这不等于休眠保活**：目标固件可按 shell UID 回收进程，休眠后可能需要人工重启；没有自动守护或开机自启。

#### 缓存与时钟语义

单采集器每轮读取一次属性表，默认周期 1000ms（不允许更快），慢采集不补跑积压轮次。
多个快照请求不增加 Binder 读取次数；单属性失败不会中断其它属性。
`seq` 统计采集轮次而不是请求次数；`conn` 统计成功建立属性服务连接次数，不代表车辆唤醒次数。
`sampling` 表示一轮正在执行，`sample_age_ms` 是距最近完成一轮的本地单调年龄，`poll_ms` 是该轮耗时；
Binder 卡住时仍可读取旧缓存和增长的年龄，不会强制取消事务，也不能以 ping 成功代替数据健康检查。

- `v` / `ts` / `st`：最近一次成功且状态可用的原始值、VHAL 时间戳、状态；不猜测挡位/门/安全带枚举或速度单位。
- `latest_ok` / `latest_error` / `latest_st`：最近采集结果；失败时保留旧值用于诊断，不能把旧值视为当前有效值。
- `read_age_ms`：本地单调时钟计算的距最近一次成功读取的时间；初始无成功值时为 null。
  使用方须结合 `latest_ok`、状态、自己的 TTL 判断可用性；Binder 读成功也不保证 ECU 刚更新过。
- `age_ms`：VHAL 原始时间戳与车机时钟之差，**仅作时钟偏移诊断，不用其绝对值判断新鲜度**。
- `chg_ms`：值内容多久没有变化；数组按内容比较。停车时长期不变是正常情况，不等于数据过期。

仅收录 Issue 明确列出 ID 的属性，不补猜缺失的行程字段；`list` 是本原型实际采集表。
`raw` / `log` / `applog`、派生里程、历史轨迹、LAN 监听均未实现并拒绝请求。
本原型只读本机缓存，无法通过它在客户端注册新的采集属性。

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

9. **打灯盲区影像是"单写者"模型，这是不花屏的全部原因**。
   影像区固定 960×540：打左灯占左半屏 `x 0–960`、打右灯占右半屏 `x 960–1920`，纵向 `y 60–600`
   （顶部让出档位条、底部让出电量/续航/时间，960:540 严格 16:9 不拉伸）。

   车机把画面**预先缩放到 640×360 并转成 RGB565**，以 raw 帧经 TCP（默认 `:9002`）推过来；
   仪表将其最近邻放大到 960×540 后写入 fb1，兼容已有 960×540/压缩帧协议。
   反过来（JPEG/H.264）都不可行：仪表 JPEG 软解实测约 20M 像素/s，960×540 一帧 26ms，
   只够 6~10fps 还要吃满一个核；链路又只有 92Mbps，裸 565 跑 15fps 需要 15MB/s。

   并发模型是三条硬规则，缺一条就会花屏：
   - **网络线程从不碰 fb1**，只负责收帧、解压、放进深度为 1 的槽（保新丢旧）；
   - **主循环是 fb1 的唯一写者**，每轮从槽里取最新帧写入影像矩形；
   - 上屏时用 `rect.minus` 把影像矩形从脏矩形里**减掉**，拆成最多 4 块分别 blit。
     脏矩形可能横跨影像区（左右两侧同时变化时 `prev.union(nd)` 就是整屏），
     不减就会用 canvas 里的透明像素把影像盖成黑块。

   换侧/撤区时，主循环先把旧矩形 `clearBox` 并把旧矩形并进 `prev` 强制重绘，
   否则会留下上一侧的画面残影。撤区触发条件：收到 `side=0`、TCP 断开、800ms 无新帧、
   倒挡整块隐藏、充电页接管、屏幕关闭。正常熄灯由车机主动断开推流，仪表在断开投出的
   撤区帧上立即恢复（毫秒级）；800ms 无新帧只作网络/相机异常的兜底。

   **ARMv7 的 64 位原子必须对齐**：`atomic.Load64` 在 32 位 ARM 上要求地址 8 字节对齐，
   结构体里的裸 `int64` 字段不保证（Go 文档明确由调用方负责）。
   第一版就用裸 `int64` 存收帧时间戳，实机启动即 `unaligned 64-bit atomic operation` panic。
   现在一律用 `atomic.Int64` / `atomic.Int32`（它们的 `align64` 标记让编译器补齐对齐）。

10. **本地 adb 首次授权只弹一次框**。
    adb 协议里 `AUTH(3)` 是"我有新钥匙，请决定信不信"，只能上报一次。
    `AdbClient.connect()` 先用签名试；签名被拒才上报公钥触发「允许 USB 调试」弹框。
    用户点允许后，adbd 会在**同一条连接**上再发一帧 TOKEN 要求重签（证明持有私钥），
    这帧必须回 `AUTH(2)` 签名——若又回 `AUTH(3)`，车机框架会当成新的密钥请求再弹一次框。
    判定状态因此是"公钥是否已上报"，不是"这是第几帧 TOKEN"。
    公钥上报有 60s 进程级冷却（点「取消」后重连不重复弹框），点「重新授权」会清掉冷却。
    等待期间不重发公钥心跳；EOF 立即标记死连接并抛错重连，不再空转到超时。

   配置在 `config.json` 的 `video` 段：`{"enable": true, "port": 9002}`。
   **默认关闭**，且字段缺失按关闭处理——影像会盖住半屏，不能像 `popupHide` 那样"缺失即开"。

   **包名与本机安装器**：车机 APK 的 applicationId 是 `com.xiaopeng.clusterassist`（与 Java 源码包一致）。
   曾经改成 `com.xiaopeng.qa.camera` 以命中相机服务内置的 AVM 白名单，但本机当前固件
   （`XMARTQXZHE28F5_V5.10.0.8814_…_USER_Release`）的安装器对这类特权包名要求平台签名，
   `adb install` 会直接报 `INSTALL_FAILED_INVALID_APK … isPlatSigned:false cannot install: com.xiaopeng.qa.camera`，
   而本项目只有 AOSP testkey，装不进去，因此又改回本地测试包名。代价是「qa.camera 才进 AVM 白名单」
   这条前提不再成立，**四宫格视角切换是否仍生效需要实车按新包名复核**。
   车机端授权与视野选择（`MainActivity` / `AvmMode` / `MirrorSource`）：
   - **独立「打灯影像」设置页**：侧栏独立入口集中管理相机、仪表/车机输出和取景；「显示内容」页不再重复这些设置。
     页面顶部「相机授权」按钮优先通过已授权的 APP 内本地 ADB 执行 `pm grant ... CAMERA`（车机无法跳系统设置时也可用），失败才退回系统授权框；单独授权不会启用影像；「启用打灯影像」仍是默认关闭的总开关。
     拒绝则不保存开启；永久拒绝可明确确认后进入应用权限设置，返回重新核验。取消、销毁、失效回调不能偷偷启用，已有授权继续有效，不需要外部授权命令。
   - **车机悬浮窗（可选、默认关闭）**：先开启总开关，再开启「车机悬浮窗」；单独的「悬浮窗授权」按钮优先通过 APP 内本地 ADB 执行 `appops set ... SYSTEM_ALERT_WINDOW allow`，授权本身不打开任何输出；本地 ADB 未授权时按钮会提示先到「连接仪表」页完成 ADB 授权。
     总开关关闭会清除附加输出开关。拒绝/取消/返回仍未授权均保持关闭，不循环申请；运行中撤权或服务销毁会安全隐藏窗口。
     相机优先以 1920×1080 四宫格采集（每格 960×540）；单个 `MirrorSource` 把 640×360 网络帧和车机本地 960×540 帧分别提交，不增加 Camera2 设备、Surface 或 AVM 模式写入；仪表连接失败不阻塞本地画面。
     16:9 悬浮窗：双击进入编辑（任何挡位），拖动画面移动、拖右下角缩放，双击或点左上角“完成”退出；左右位置分别保存，宽度两边共用（240dp 到屏幕可用宽度）。非编辑时不抢焦点，但窗口范围内会接收触摸（双击所需），请避免遮挡中控常用操作区。
     窗口采用普通应用悬浮类型、完全不透明；窗口内触摸会被悬浮窗接收（双击编辑），编辑和行驶中都须核对是否遮挡中控安全信息。
     熄灯/双闪/倒挡/未知挡位停止时立即请求撤窗，不保留透明离屏窗口；断流 800ms 自动撤窗，过期 UI 任务和上一会话/方向帧不能重新显示。
     缓冲始终只保留最新一帧并复制源数组，窗口绘制失败不影响仪表支路，重试至少间隔 2 秒；窗口隐藏不另行控制或抢回 AVM 模式。
     共享的是同一次采集和裁剪结果，不承诺两块屏幕物理同步（网络与 UI 调度会产生不同延迟）。
   - **灯信号与撤区时延**：XUI 只上报转向灯的亮/灭（约 480ms 亮、480ms 灭），没有拨杆开关量。
     「仍在这个方向」按最近一次相变（亮或灭）保持 800ms：跨得过灭相不会每 480ms 闪断，
     拨杆回位时最后那次灭事件立即成为基准，800ms 内撤区（原实现只认「亮」，要多等 1.6s）。
     门控每 50ms 轮询一次挡位与灯信号；已知熄灯时停相机并断开推流 socket，
     仪表按断开立即撤区，不再靠 800ms 断流阈值收尾。
   - **左右灯使用同一路 AVM 合成流**：四路鱼眼并非左右各开一个独立相机。
     鱼眼模式使用命令通道 0；相机列表含 `0` 时打开 `0`，使用 `video51` 等命名时打开第一路（沿用参考实现的映射）。
     左灯取四宫格左下、右灯取右下，再应用各侧取景参数。关闭鱼眼模式才使用手动相机 ID，并原样推整幅流；
     手动 ID 不存在则停止，不再悄悄换成另一相机。
   - **先记录、再切换、正常结束还原**：每个采集会话首次写参数前记录进入前的 AVM 模式，且只记录一次；
     读不到原模式就不改视角、不打开相机。重复准备和开流后重发都不能把快照改成本应用自己的模式 8。
     普通灭灯有条件恢复这份原模式（含有效值 0、原本就是鱼眼的 8），不是固定退回某个默认视角。
     快照仅包含本功能修改的 `display-mode`，不保存/重放未知整包 vendor 参数；不声称恢复完整 HAL 内部状态、原厂窗口或占用关系。
   - **主动选视角，而不是沿用上次 360/倒车画面**：每次启动采集发送仅含 `display-mode=8` 的参数，
     避免带入参数对象里的历史配套字段；相机 `onOpened` 后再次发送，覆盖开流前命令未生效的情况。
     普通反射调用正常返回只代表下发；返回拒绝、读回未见模式 8、参数接口缺失时不启动四宫格推帧，
     不把未知画面错裁成侧视。读回通过后还有 250ms 丢帧稳定期；采集中每 200ms 检查一次参数模式，变化即停止。
   - **单相机所有者与退出**：Camera2 操作在进程唯一 owner 线程串行化；停止立即失效旧回调，
     迟到的 `onOpened`/`onConfigured` 只关闭旧资源。上一设备未收到 `onClosed` 不允许新设备打开，超时保持不可用。
     异步打开/配置超过 3 秒即失效，但未关闭设备的所有权仍保留。同侧失败间隔 2 秒重试，累计 3 次后须灭灯再触发。
     **倒挡优先，保留原厂倒车逻辑**：倒挡或挡位未知均先于灯信号让位，不触发打灯影像；倒挡后短暂丢失挡位也不能重开。
     只有重新读到明确非倒挡挡位才可按灯状态启动；挡位每次只采样一次，按各来源的倒挡枚举判断。
     倒挡、挡位未知、服务销毁均撤销已排队的旧还原，不写回旧视角覆盖原厂倒车画面；功能关闭后仍监测倒挡以取消迟到还原。
     普通灭灯或明确非倒挡时关闭功能/主开关，仅在已知进入前模式、原厂让位标记未变化且参数仍为四宫格时单次尝试恢复，
     不猜测默认模式 21。同步查询返回后、写模式和打开相机前再次检查取消，避免查询期间已让位还继续启动。
     无法由模式读回识别仍使用模式 8 的外部接管，亦不保证还原命令被 HAL 应用。
   - **参考依据与边界**：对照 [P7_ViewAssist 的相机生命周期修复分支](https://github.com/zgaiss/P7_ViewAssist/tree/75028c228c0101070b9967dcecc05d8bd846472e)
     的权限入口、普通 vendor set、Camera2 同源取流和过期回调隔离原则；参考分支不使用 early API，也未验证实时像素视角。
     本实现正常采集不依赖猜测的 early API。`getCmdControlParameters` 读回可能是参数缓存，**模式 8 不是光学内容正确的证明**。
     主机 fake 测试和 APK 构建不能替代实车验收；若固件不支持可靠读回，功能会停止而非降级显示可疑侧视。
     HAL 永久不回 `onClosed` 时有意保留所有权并停止重开；已进入的同步 vendor/CameraManager 调用无法撤销，
     若阻塞 owner，线程内超时器也无法打断。200ms 轮询与 HAL 调用并非物理原子事务，仍需目标固件驻车验证接管时序。
   - **取景偏向车尾（APP 内可调）**：四宫格每格默认整格=该侧完整鱼眼。真机调定「放大 2 倍
     突出车尾、舍弃车头」：右灯窗口右移 `panx=+0.8`、左灯因鱼眼镜像取 `-0.8`，各存一套不共用。
     **调节入口**：APP「打灯影像」页 →「取景微调（放大车尾，舍弃车头）」区：
       - 总开关：开=按参数微调，关=整格显示完整鱼眼。
       - 左右各三组步进器（放大倍数 1.0~3.0 / 左右偏向 −1~+1 / 上下偏向 −1~+1），
         点 `−`/`+` 每次 0.1，**打灯状态下实时生效下一帧就变**，并自动存盘（改完不用装机）。
       - 「复位默认」按钮恢复出厂值（右 2.0/+0.8、左 2.0/−0.8）。
       参数落在 SharedPreferences 的 `quad*` 键，进程重启后打灯时自动恢复。
     **adb 调试口**（等价、无需打开 APP）：`am broadcast -n
     com.xiaopeng.clusterassist/com.xiaopeng.clusterassist.AvmReceiver -a
     com.xiaopeng.clusterassist.AVM --ei side 2 --ef zoom 2.0 --ef panx 0.8 --ef pany 0`
     （`side` 0=左右都设/1=左/2=右；`--ef zoom 0` 复位整格）。注意广播只改本次进程内存、
     不写盘，重启后以 APP 存的值为准。
   - 参数读回按 getter → flatten → 内部 `mMap` 兼容不同固件；失败会记录原因，但不视为当前画面已确认。

11. **「彻底清理」和「卸载」不是一回事**。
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

12. **运行态数据走 HTTP 长连接，不再定时写 eMMC**（Issue #9 的 P1 首批切流，实现见 #48）。

    原来的通路是「车机定时写文件、仪表轮询 mtime」：`ext.json` 每推一次就在 eMMC 上写 `.new` 再 `rename`（歌词换行 ≤400ms、盲区变化即刻），
    `status.json` 更是固定 2 秒一次、一天约 4.3 万次写。这两类数据只有几 KB、只对"当前这一刻"有意义，不需要持久化语义。

    现在仪表起一个 HTTP 服务（默认 `:9003`），车机主动连上来：

    | 端点 | 方向 | 语义 |
    |---|---|---|
    | `POST /v1/ext` | 车机 → 仪表 | 完整 ext 快照（字段与 `ext.json` 相同），只进内存；超 64KB 回 413、坏 JSON 回 400 |
    | `GET /v1/status` | 仪表 → 车机 | NDJSON 流，一行一帧、2 秒一帧；连接存活即"车机在位" |

    - **ext 的时效仍是 `ext.ttlMs`**，只是起点从"文件 mtime"换成"仪表收到时刻"。超过 TTL 只保留日夜、清掉电压/导航/歌词/盲区，和文件通道完全一致。
    - **长连接数据不新鲜时自动回落 `ext.json`**：车机 app 的 POST 失败会退回 FTP，仪表不能抱着内存里的旧数据不放。
    - **状态在线时 `status.json` 停止写盘**，状态流断开后下一拍恢复写（正常断开 ≤2 秒；异常断网要等一次写失败，通常再多一拍）；
      `Deploy.statusRaw()` 在长连接新鲜（8 秒内）时直接取内存帧，否则读文件。
      两条来源是同一份 JSON，状态页、版本自检和 `probeAlive` 都不用改判断口径。
      代价是：长连接在线时 `status.json` 是旧的，`p7assist status` 这类离线诊断看到的不是实时值——要看实时状态就直接读状态流（`curl -N 172.20.1.40:9003/v1/status`）。
    - **允许多条状态流并存**（车机重连的重叠期、现场 `curl` 诊断都不会把 App 挤掉），状态投递是深度 1 的通道 + 非阻塞发送：车机不读只会丢帧，绝不阻塞 20fps 渲染主循环。
    - **兼容**：新 APK + 旧仪表 → 连不上，退回 FTP；旧 APK + 新仪表 → 没有客户端，读写文件的行为与改动前完全一致。
      `config.json` 的 `link.enable` 用指针解析，**缺这一段的旧配置按"开"处理**，否则用户不点一次设置就永远连不上。
    - **端口**：9000 是车机端 `nc` 中继、9002 是打灯影像、9003 是这条长连接，30510 是管理通道。监听无鉴权，
      与 FTP（root/空密码）、30510、9002 同一信任域，只能改显示数据。

13. **电压/车内温度/高精度胎压改走车机常驻代理（carprobe）**。

    这三项原来走一次性的 `p7volt.Probe`：每个样本要 fork 一个 ART 运行时，**实测 0.95 秒墙钟、0.14 秒 CPU**，
    所以只能 10 秒取一次。`tools/carprobe` 是一个 shell UID 的常驻采集代理（CarProperty 直读、1 Hz、只监听
    `127.0.0.1:17666`），实测 26 项属性 **0.2% 单核**、环回快照 **~10 ms**、值实时（右后门开合 1 秒内可见）。

    - App 侧：`CarProbe` 负责部署 `assets/p7carprobe.jar`、用一条**长命 shell 流**把代理挂起来（一次性 shell
      一关闭 adbd 会把子进程带走，实车踩过）、每 10 秒读一次快照；代理起不来就原样回落到一次性探针。
    - 代理用 `createFile` 写 pid 文件：上次被 kill/车机重启后残留的 `agent.pid` 会让它起不来，所以启动前先清。
    - 快照端口固定 17666，目录固定 `/data/local/tmp/p7-carprobe-app`（与开发侧 `deploy.py` 的目录分开）。
    - **导航和红绿灯也搬进代理**：代理另开两条 daemon 线程——
      红绿灯盯 `/sdcard/Android/data/com.xiaopeng.light/cache/log/*.log` 最新那个文件、按偏移只读新增、保留最后 32KB；
      导航起一个常驻 `logcat -v epoch -s NAV_XUINavigationInfoUpload NAV_BaseGuidePanel` 子进程、保留最后 400 行。
      两者通过行协议 `tl` / `nav` 两个命令取文本，App 侧不再为它们起 adb shell。
    - **节拍**：慢循环改成自适应——代理在线 **1 秒**一轮（快照 1~5ms），代理不在才回到 10 秒（要起 0.95s 的一次性探针）；
      导航轮询 **500ms**、红绿灯 **250ms**（都是 1~3ms 的环回读）。内容没变时 `doPush` 内部去重，不会每秒都发。
    - 剩下的 adb 直连只在代理不可用时作为回落路径存在。

---

## 五、目录

仓库顶层：

```
README.md          本文
AGENTS.md          协作规则（Issue / PR / README 同步 / 自查，改动前必读）
build-all.sh       一键构建（自动适配 macOS / Windows）：测试 → 暂存目录交叉编译 → 打 APK
carpad/            车机 Android App
instrument/        仪表端 Go 守护进程
tests/             相机/悬浮授权、AVM 参数、Camera2 生命周期、同源分流/悬浮窗、长连接主机回归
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
    CameraPermissionState.java  相机/悬浮窗授权与仅授权/启用事务状态机
    AvmMode.java MirrorAvmSession.java  厂商视角下发、一次性快照与会话门控
    MirrorTriggerGate.java  挡位/灯信号优先级（倒挡与未知挡位让位）
    TurnLamp.java           转向灯相变窗口（480ms 灭相不误判为熄灯）
    MirrorSource.java MirrorPush.java  单路 Camera2 采集与仪表推流
    MirrorFrameSink.java MirrorFrameFanout.java  同源非阻塞双输出分发
    MirrorPreviewFrames.java MirrorOverlay.java  最新帧邮箱与普通应用悬浮窗
    PushService.java       常驻推送：ext（长连接优先）/配置/充电资源；长连接保活
    IcLink.java            车机→仪表 HTTP 长连接（ext POST + 状态流，无 Android 依赖）
    CarProbe.java          常驻车辆数据代理的客户端与生命周期（电压/车内温度/高精度胎压）
    Deploy.java            FTP 部署与状态读取（状态优先取长连接）
    ChargeAnim.java        逐帧投屏（仪表缺播放器时的回落通道）
    Ftp.java IcRpc.java IcRelay.java    传输层
  assets/
    p7assist               仪表端二进制（构建后替换）
    p7videoplay            视频播放器（第三方，见第七节）
    charge.pack            充电动画帧包（P7VP）
    chargeanm/*.jpg        逐帧投屏兜底帧
    Alibaba-PuHuiTi-Regular.ttf   中文字体
    full-cleanup.sh        彻底清理脚本（传到 /data/.p7cleanup 执行，见第四节第 11 条）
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
  link_srv.go      :9003 HTTP 长连接：ext 进内存、状态流回推（见第四节第 12 条）
  ext.go           车机 ext → snapshot 的字段折算与时效（长连接与文件通道共用）
  mirror.go        打灯影像：帧头协议、影像区几何（见第四节第 9 条）
  mirror_srv.go    打灯影像：TCP 收帧、zstd 解压、帧槽交接
  rectutil.go      矩形减法（把影像区从脏矩形里裁掉）
  bgmap.go         原厂底图色值表取样：歌词卡片底色按屏幕坐标从底图取色
  bgmap_data.go    色值表数据，由 tools/gen_bgmap.py 生成，勿手改
  ...
```

---

## 六、已知限制

- carprobe 为开发侧原型，尚未验证目标车机的 shell 隐藏 API/Binder 权限、属性语义、休眠回收和真实 CPU/时延；不能沿用 Issue 中另一版本的实测数字作为本实现的性能结论。
- carprobe 仅监听 loopback，无认证；设备上其它本地进程或有 adb 授权的人可读取缓存，包含车辆状态等隐私数据。不要转发到公网/局域网，不要把快照或设备日志直接入库。
- fb1 单缓冲 → 10fps 下仍有约每秒 1 次撕裂，非 bug。
- 充电桩类型（直流/交流）要观察 120 秒会话峰值才下结论，前 2 分钟显示"未判定"。
- `get_host_icm_charging_duration` 返回 `[-1,0,0]`，充电时长不可用。
- 电池温度/充电口温度在部分桩上返回 0 且 `cellOK/portOK=false`。
- 仪表固件升级后属性名/枚举可能变化，需重新标定（App 内「充电数据自检 → 查看充电原始数据」可以导出原始值）。
- 打灯影像跟随相机 15–30fps 自适应：鱼眼模式优先以 1920×1080 采集（四宫格每格 960×540），仪表网络流仍为 640×360 raw（链路约 11MB/s），车机悬浮窗使用同一帧源在本机转出的 960×540 原生分格 RGB565，清晰度不再受网络分辨率限制（每帧多一次缩放，约 +4ms）。仪表影像由解码线程直写 fb1，实际显示帧率跟车机推流一致，主循环 20fps 只负责界面重绘。
- 相机为厂商共享资源，打灯视角/退出及本次新增悬浮窗尚未在目标实车验收；参数读回不能确认实际像素，普通模式恢复只是有条件尝试。
  挡位编码已在本车挂挡实测为 P=4 / R=3 / N=2 / D=1（XUI 与 CarProperty 同源）；未知/越界值保守让位，换车或固件升级后仍需驻车重新核对。
  请在驻车、可恢复条件下检查：上次 360/倒车后左右灯真实视野、快速换侧、倒挡抢占、松灯还原；
  相机与悬浮窗的拒绝/永久拒绝/设置返回授权、运行中撤权、快速开关和服务重启无旧帧复活；仪表离线仍可显示本地影像，断流及时撤窗。
  核对窗口不遮挡原厂安全信息、触摸不被阻断（不同固件可能仍限制穿透）。无把握时保持影像关闭，勿以此替代后视镜。
- 影像功能需要车机端主动推流；车机没推时仪表侧完全静默，`video.enable=true` 也不会多占 CPU。
- **长连接（:9003）与 FTP 的兼容边界还没在实车上验收**。
  主机测试只覆盖协议、内存交接、断流重连和状态门控；真机必须复核四件事：长连接在线时 `status.json` 的 mtime 是否真的停住、
  `ext.json` 是否不再产生写入、断链后是否 ≤2 秒恢复写盘、仪表热升级后车机能否自动重连。
  HTTP 这条链路的前提（车机能主动连仪表）来自 Issue #9 的前期验证，本次没有重新验证物理链路。

### 仪表端部署约束（真机踩出来的，别绕）

1. **ftpd 不支持 `SITE CHMOD`**，新建文件一律 `644`，只有**覆盖已存在文件**才保留原权限。
   所以部署新二进制必须走 `p7assist.new` + 热升级（`syscall.Exec` 原地替换，PID 不变），
   **不要 `STOR` 覆盖 `p7assist` 本体** —— 会掉执行位，重启后 `p7boot.sh` 起不来。
   `p7boot.sh` 每次开机自己 `chmod 755`，是唯一能自愈的兜底。
2. **30510 通道在仪表重启窗口期"连得上但零响应"**，不是通道坏了。车机 `adb server` 也会
   卡成 `device offline`，命令根本没发到车上。判断通道死了之前先 `adb kill-server` 重来一遍。
3. **影像帧头第 5 字节是 codec**（`0=raw / 1=zstd`）。写错不会报错，服务端走 raw 分支长度
   校验失败后**静默丢帧**，表现是连接 ESTABLISHED、Send-Q 一直积压、画面不出、日志空白。
4. 车机 → 仪表链路实测 **11.01 MB/s（92 Mbps）**，写屏 **175 MB/s**，JPEG 软解约 **20M 像素/s**，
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
