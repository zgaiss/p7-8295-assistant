package com.xiaopeng.clusterassist;

import android.content.Context;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.InputStream;
import java.util.List;

/**
 * 部署与运维操作：部署/升级/诊断仍走 FTP 落到仪表 /data/p7assist/；
 * 运行态数据（ext / status）优先走 {@link IcLink} 长连接，连不上才退回文件。
 *
 * 约定（与仪表端守护进程一致）：
 *   config.json   写完即热加载，无需重启
 *   ext.json      旧通道：车机推送的电压/导航/日夜，超过 ttlMs 忽略；
 *                 长连接在线时不再写它（见 {@link #pushExt}）
 *   status.json   守护进程每 2 秒回写；长连接在线时改由状态流回推，
 *                 文件停止写入，断开后 ≤2 秒恢复（见 IcLink）
 *   p7assist.new  新二进制，守护进程发现后校验 ELF 并原地 exec 升级
 *   restart       触发守护进程重新载入
 *   stop          让守护进程清屏、关层并退出（之后需要 shell 才能再拉起）
 */
public class Deploy {
    public static final String DIR = "p7assist/";
    public static final String P_BIN = DIR + "p7assist";
    public static final String P_NEW = DIR + "p7assist.new";
    public static final String P_CFG = DIR + "config.json";
    public static final String P_EXT = DIR + "ext.json";
    public static final String P_STATUS = DIR + "status.json";
    public static final String P_LOG = DIR + "log/hud.log";
    public static final String P_BOOTLOG = DIR + "log/boot.log";
    public static final String P_CTL = DIR + "p7assistctl";
    public static final String P_FONTS = DIR + "fonts/Alibaba-PuHuiTi-Regular.ttf";
    /** 视频模式：仪表本地播放器（静态 ARM）+ P7VP 帧包 */
    public static final String P_PLAYER = DIR + "p7videoplay";
    public static final String P_PACK = DIR + "charge.pack";
    public static final String P_BOOT = DIR + "p7boot.sh";
    public static final String P_WATCH = DIR + "p7watch.sh";
    public static final String P_INSTALL = DIR + "install-autostart.sh";
    public static final String P_UNINSTALL = DIR + "uninstall-autostart.sh";
    /**
     * 彻底清理用的脚本与结果文件。故意放在 p7assist/ 之外：
     * 清理要删的就是 p7assist 整个目录，脚本放里面会把自己删掉。
     */
    public static final String P_CLEAN_DIR = ".p7cleanup/";
    public static final String P_CLEAN = P_CLEAN_DIR + "full-cleanup.sh";
    public static final String P_CLEAN_OUT = P_CLEAN_DIR + "result.txt";
    /** 等仪表侧清理脚本跑完的上限（实测 <5s，留足余量给慢盘） */
    private static final long CLEANUP_WAIT_MS = 45000;

    private final Context ctx;
    private final Prefs prefs;
    private Ftp ftp;
    /** 上次 finalizeInstall 是否成功用 SITE CHMOD 赋了权限（决定 shell 命令长短） */
    public boolean lastChmodOK = false;
    /** 上次 finalizeInstall 的逐步诊断，失败时显示在弹窗里，便于远程排查 */
    public String lastDiag = "";
    /** 上次彻底清理里，车机侧（tmp/Download）是否也清干净了；UI 用它决定文案 */
    public boolean lastHostCleanOk = false;

    public Deploy(Context ctx, Prefs prefs) {
        this.ctx = ctx;
        this.prefs = prefs;
    }

    public Ftp ftp() {
        if (ftp == null) ftp = new Ftp(prefs.host, prefs.port, prefs.user, prefs.pass);
        return ftp;
    }

    public void reset() {
        if (ftp != null) ftp.close();
        ftp = null;
    }

    public boolean ping() {
        return ftp().ping();
    }

    /**
     * 读仪表状态：长连接在线且够新就用内存里那一帧，否则读 status.json。
     *
     * 两个来源是同一份 JSON（仪表 writeStatus 只是把落盘换成 socket 推送），
     * 所以调用方（状态页、版本自检、probeAlive）不用区分。
     */
    public String statusRaw() throws Exception {
        String live = IcLink.statusJson();
        if (live != null) return live;
        byte[] b = ftp().get(P_STATUS);
        return new String(b, "UTF-8");
    }

    public JSONObject status() throws Exception {
        return new JSONObject(statusRaw());
    }

    /**
     * 投一帧充电动画给仪表（charge.frm）。
     *
     * 为什么由车机出帧：仪表那颗 CPU 自己播全屏动画，一帧（解码+转画布+上屏）
     * 要 400ms 以上，跟着 30fps 的渲染循环画就是整块卡死。车机算力够，负责出帧，
     * 仪表只做解码+上屏。
     * 先写 .tmp 再改名，仪表那边靠 mtime 变化判断有新帧，不会读到半截文件。
     */
    public boolean pushChargeFrame(byte[] jpeg) throws Exception {
        if (jpeg == null || jpeg.length < 512) return false;
        String tmp = DIR + "charge.frm.tmp";
        String dst = DIR + "charge.frm";
        ftp().put(tmp, jpeg);
        if (!ftp().rename(tmp, dst)) {
            // 某些 FTP 实现要求目标不存在；删一次再改名
            ftp().delete(dst);
            return ftp().rename(tmp, dst);
        }
        return true;
    }

    /** 读仪表端充电原始值（chgraw.json，由 daemon 每秒落盘）；读不到返回 null */
    public String chargeRaw() {
        try {
            byte[] b = ftp().get(DIR + "chgraw.json");
            return new String(b, "UTF-8");
        } catch (Throwable t) {
            return null;
        }
    }

    public String logTail(int maxBytes) {
        try {
            byte[] b = ftp().get(P_LOG);
            int from = Math.max(0, b.length - maxBytes);
            return new String(b, from, b.length - from, "UTF-8");
        } catch (Throwable t) {
            return null;
        }
    }

    /** 推送显示设置（全局开关也在里面）。先传 .new 再改名，避免仪表读到半截 JSON。 */
    public void pushConfig(Prefs p) throws Exception {
        byte[] data = p.toJson().getBytes("UTF-8");
        ftp().put(P_CFG + ".new", data);
        if (!ftp().rename(P_CFG + ".new", P_CFG)) {
            ftp().put(P_CFG, data);
        }
    }

    /**
     * 视频模式资源：本地播放器 + 帧包。
     *
     * 逐帧推 JPEG 的瓶颈不在网络：仪表每帧 decode 20~34ms + 缩放 18~28ms + 写屏 37~46ms，
     * 一帧就要 90ms（≈11fps）。改成"帧包一次性传完 + 仪表本地 24fps 播放"之后实测满帧，
     * 见《充电视频模式》说明。这里只在文件大小不一致时上传，避免每次开充电页都传 6.5MB。
     *
     * @return 本次上传的字节数（0 = 两边一致，无需上传）
     */
    public long pushChargeVideo(Ftp.Progress progress) throws Exception {
        long total = 0;
        total += pushPlayerIfDiff(progress);
        total += pushAssetIfDiff("charge.pack", P_PACK, progress);
        // 无条件补权限：pushAssetIfDiff 在远端大小相同时会跳过，
        // 早期以 644 落地的文件就再也没机会修正，播放器会一直 permission denied。
        ftp().chmod(0755, P_PLAYER);
        return total;
    }

    /**
     * 播放器按内容 md5 比对，不一致才重传。
     *
     * 为什么不能用大小比：换了几版播放器（C 版 2580952、Go 版 1966232）之后又回来改过一次，
     * 有过两个不同实现大小完全相同的情况，只看大小会把新版判成"已就绪"永远不更新。
     * 播放器只有 2MB，App 侧算 md5 是毫秒级；远端留一个 playerver 文件存上次的 md5。
     *
     * @return 本次上传字节数（0 = 仪表上已经是同一份）
     */
    private long pushPlayerIfDiff(Ftp.Progress progress) throws Exception {
        byte[] b = readAsset("p7videoplay");
        if (b.length < 100000) return 0;
        java.security.MessageDigest md = java.security.MessageDigest.getInstance("MD5");
        byte[] d = md.digest(b);
        StringBuilder sb = new StringBuilder();
        for (byte x : d) sb.append(String.format("%02x", x));
        String want = sb.toString();

        String have = null;
        try {
            byte[] r = ftp().get(DIR + "playerver");
            if (r != null) have = new String(r, "UTF-8").trim();
        } catch (Throwable ignored) {
            // 文件不存在：当成没版本，走上传
        }
        // 双保险：光看 playerver 不够 —— 只要有一处删文件时漏掉标记，
        // 就会出现"标记说已就绪、文件其实不在"的状态，播放器再也传不上去。
        // 所以除了 md5 一致，还要求远端文件真的在、大小也对。
        if (want.equals(have) && ftp().size(P_PLAYER) == b.length) return 0;

        File f = assetToFile("p7videoplay", "p7videoplay.bin");
        String tmp = P_PLAYER + ".part";
        ftp().putFile(tmp, f, progress);
        if (!ftp().rename(tmp, P_PLAYER)) {
            ftp().delete(P_PLAYER);
            if (!ftp().rename(tmp, P_PLAYER)) {
                ftp().putFile(P_PLAYER, f, progress);
                ftp().delete(tmp);
            }
        }
        ftp().put(DIR + "playerver", want.getBytes("UTF-8"));
        return b.length;
    }

    /**
     * 还原充电动画包：删掉仪表上的本地播放器和帧包。
     *
     * 依据：仪表端 daemon 每轮主循环用 videoUsable() 判断资源是否齐备
     * （p7videoplay > 100KB 且 charge.pack > 100KB）。两个文件删掉之后
     * videoUsable() 立即为假 → wantVideo 为假 → daemon 在下一轮（50ms）
     * 自动退出视频模式并 stopVideo() 停掉正在跑的播放器，
     * 不需要额外下信号，也不会留下继续占着 fb1 的孤儿进程。
     *
     * 之后充电时充电页拿不到背景图（paintChargeBg 返回 false），整块不绘制，
     * 屏幕露出原厂充电界面；要恢复本地动画，点「上传资源」即可从 APK 重新推回。
     *
     * 删除结果用 LIST 复核而不是 SIZE：SIZE 在"文件不存在"和"连接失败"时
     * 都返回 -1，分不清两者，会把断连误报成删除成功。
     *
     * @return 本次真正删掉的文件数（0 = 仪表上本来就没有，或 FTP 拒绝了 DELE）
     */
    public int restoreChargeVideo() throws Exception {
        int n = 0;
        if (ftp().delete(P_PLAYER)) n++;
        if (ftp().delete(P_PACK)) n++;
        // 顺带清掉上传中断留下的临时文件
        ftp().delete(P_PLAYER + ".part");
        ftp().delete(P_PACK + ".part");
        // 必须一起删版本标记：playerver 存的是"仪表上那份播放器的 md5"，
        // 文件删了标记还在，下次「上传资源」会因为 md5 相同直接跳过，
        // 结果就是播放器永远传不回去（2026-11-20 实车踩到）。
        ftp().delete(DIR + "playerver");
        // LIST 失败会抛异常，正好用来区分"真的没有了"和"根本没连上"
        List<String> names = ftp().list(DIR);
        boolean playerLeft = false, packLeft = false;
        for (String line : names) {
            String f = line.trim();
            int sp = f.lastIndexOf(' ');
            if (sp >= 0) f = f.substring(sp + 1);
            if ("p7videoplay".equals(f)) playerLeft = true;
            if ("charge.pack".equals(f)) packLeft = true;
        }
        if (playerLeft || packLeft) {
            StringBuilder still = new StringBuilder();
            if (playerLeft) still.append("p7videoplay");
            if (packLeft) still.append(still.length() > 0 ? "、charge.pack" : "charge.pack");
            throw new Exception("删除未生效，仪表上仍有：" + still);
        }
        return n;
    }

    private long pushAssetIfDiff(String asset, String remote, Ftp.Progress progress) throws Exception {
        long want = assetsSize(asset);
        if (want <= 0) return 0;
        if (ftp().size(remote) == want) return 0;
        File f = assetToFile(asset, asset.replace('.', '_') + ".bin");
        // 先传 <remote>.part 再 RENAME，让替换对仪表端是原子的。
        //
        // 仪表 daemon 现在会盯着 charge.pack 的 size/mtime，一变就重启播放器去加载新包
        // （播放器只在启动时 read() 一次包）。如果这里直接往正文件上覆盖，
        // daemon 可能在上传中途就看见 mtime 变化，去 load 一个半截包 → 启动失败 → 闪黑。
        // 走 .part 的话，正文件要么是旧的完整包、要么是新的完整包，中间不存在半截态。
        String tmp = remote + ".part";
        ftp().putFile(tmp, f, progress);
        if (!ftp().rename(tmp, remote)) {
            // 有些 FTP 实现不允许 RNTO 覆盖已存在文件
            ftp().delete(remote);
            if (!ftp().rename(tmp, remote)) {
                ftp().putFile(remote, f, progress);
                ftp().delete(tmp);
            }
        }
        return want;
    }

    /**
     * 推运行态 ext（电压/导航/日夜/歌词/盲区/红绿灯）。
     *
     * 长连接在线时直接进仪表内存，**不写 ext.json**：这条通路原来每推一次就在
     * eMMC 上写一次 .new 再 rename，歌词/盲区这种几 KB、只看当下的数据完全
     * 不需要落盘。只有长连接不可用（旧仪表、端口占用、链路抖动）才退回文件通道。
     */
    public void pushExt(String json) throws Exception {
        if (IcLink.pushExt(json)) {
            SettingsHealth.transport(prefs.host,"HTTP");
            return;
        }
        try {
            byte[] data = json.getBytes("UTF-8");
            ftp().put(P_EXT + ".new", data);
            if (!ftp().rename(P_EXT + ".new", P_EXT)) {
                ftp().put(P_EXT, data);
            }
            SettingsHealth.transport(prefs.host,"FTP");
        } catch (Exception e) {
            SettingsHealth.transport(prefs.host,"error");
            throw e;
        }
    }

    /** 设置仪表播放帧率（8~30）并让播放器重启一次 */
    public void setVideoFps(int fps) throws Exception {
        ftp().put(DIR + "videofps", (fps + "").getBytes("UTF-8"));
        ftp().put(DIR + "restartvideo", new byte[]{'1'});
    }

    /**
     * 设置写屏前是否等垂直同步。
     *
     * on：撕裂线固定在同一个位置，但帧周期被量化到 16.7ms 的倍数，
     *     一帧写不满时可能从 24fps 掉到 20fps；off：更容易跑满，撕裂位置随机。
     */
    public void setVideoVsync(String mode) throws Exception {
        if ("off".equals(mode)) {
            ftp().put(DIR + "videovsync", "off".getBytes("UTF-8"));
        } else {
            ftp().delete(DIR + "videovsync");
        }
        ftp().put(DIR + "restartvideo", new byte[]{'1'});
    }

    /**
     * 设置写屏方式：pwrite（播放器默认）或 mmap。
     *
     * 播放器里两条路：pwrite 每帧要走系统调用 + 内核 copy_from_user；
     * mmap 把显存映射进进程直接 memcpy，少一次拷贝。快不快取决于映射的缓存属性，
     * 所以做成可切换、用「刷新状态」里的写屏耗时实测对比，别靠猜。
     */
    public void setVideoWrite(String mode) throws Exception {
        if ("mmap".equals(mode)) {
            ftp().put(DIR + "videowrite", "mmap".getBytes("UTF-8"));
        } else {
            // 删文件即回到播放器默认的 pwrite
            ftp().delete(DIR + "videowrite");
        }
        ftp().put(DIR + "restartvideo", new byte[]{'1'});
    }

    /** 仪表端视频资源大小：[播放器, 帧包]，缺失为 0 */
    public long[] videoResSize() {
        try {
            return new long[]{ftp().size(P_PLAYER), ftp().size(P_PACK)};
        } catch (Throwable t) {
            return new long[]{0, 0};
        }
    }

    /**
     * 诊断用：[播放器, 帧包, 播放器.part, 帧包.part] 的远端大小。
     *
     * .part 有值说明上传正在进行或中途断掉 —— 这时候「检查资源」会看到正文件缺失，
     * 很容易误判成"没传上去"，其实是还没传完。
     */
    public long[] videoResDiag() {
        try {
            return new long[]{ftp().size(P_PLAYER), ftp().size(P_PACK),
                    ftp().size(P_PLAYER + ".part"), ftp().size(P_PACK + ".part")};
        } catch (Throwable t) {
            return new long[]{0, 0, 0, 0};
        }
    }

    /** 仪表上记录的播放器版本（md5），空 = 没有记录 */
    public String remotePlayerVer() {
        try {
            byte[] b = ftp().get(DIR + "playerver");
            return b == null ? "" : new String(b, "UTF-8").trim();
        } catch (Throwable t) {
            return "";
        }
    }

    /** 让仪表重启本地播放器（视频模式调试用） */
    public void requestRestartVideo() throws Exception {
        ftp().put(DIR + "restartvideo", new byte[]{'1'});
    }

    /** 读仪表端播放器日志尾部（看真实 fps/解码/写屏耗时） */
    public String videoLogTail(int maxBytes) {
        try {
            byte[] b = ftp().get(DIR + "log/p7video.log");
            if (b == null) return null;
            int from = Math.max(0, b.length - maxBytes);
            return new String(b, from, b.length - from, "UTF-8");
        } catch (Throwable t) {
            return null;
        }
    }

    /** 触发守护进程重新载入（等价于 restart 文件） */
    public void requestReload() throws Exception {
        ftp().put(DIR + "restart", new byte[]{'1'});
    }

    /** 上传新二进制；守护进程在线会自动升级 */
    public void pushBinary(Ftp.Progress progress) throws Exception {
        File f = assetToFile("p7assist", "p7assist.bin");
        ftp().putFile(P_NEW, f, progress);
        long remote = ftp().size(P_NEW);
        if (remote != f.length()) {
            throw new Exception("上传校验失败：本地 " + f.length() + " 字节，远端 " + remote + " 字节");
        }
    }

    /** 一键部署：建目录 + 上传全部文件（二进制 + 全部脚本 + 默认配置），不覆盖已存在的 config */
    public void install(Ftp.Progress progress) throws Exception {
        ftp().mkdir("p7assist");
        ftp().mkdir("p7assist/log");
        ftp().mkdir("p7assist/fonts");
        // 中文字体：歌词显示必需（仪表内置 cjk 字体只有十几个标签字，缺它会显示豆腐块）
        if (ftp().size(P_FONTS) != assetsSize("Alibaba-PuHuiTi-Regular.ttf")) {
            File f = assetToFile("Alibaba-PuHuiTi-Regular.ttf", "puhui.ttf");
            ftp().putFile(P_FONTS, f, progress);
        }
        ftp().put(P_CTL, readAsset("p7assistctl"));
        ftp().put(P_BOOT, readAsset("p7boot.sh"));
        ftp().put(P_WATCH, readAsset("p7watch.sh"));
        ftp().put(P_INSTALL, readAsset("install-autostart.sh"));
        ftp().put(P_UNINSTALL, readAsset("uninstall-autostart.sh"));
        // 尽力赋权限：升级场景重传脚本可能被 FTP 覆盖写成 644，这里补上（SITE CHMOD 不支持也没关系，
        // 首次部署时 finalizeInstall 会再兜底；脚本本身用 sh 调用不依赖 x 位）
        for (String f : new String[]{P_CTL, P_BOOT, P_WATCH, P_INSTALL, P_UNINSTALL}) {
            ftp().chmod(0755, f);
        }
        pushBinary(progress);
        // 视频模式资源（播放器 + 帧包）：首次部署就带上，
        // 之后开通充电页时按大小比对，一致就不再传
        try {
            if (pushChargeVideo(progress) > 0) {
                ftp().chmod(0755, P_PLAYER);
                // 换了包就让仪表重启一次播放器。播放器只在启动时把 charge.pack
                // 整个读进内存，不重启就一直播旧帧（以前要「还原」再「上传」才换得掉）。
                // 新版 daemon 自己会发现换包，但这里发出的信号对旧版同样有效，
                // 两边共用 5 秒冷却，不会重复黑屏。
                requestRestartVideo();
            }
        } catch (Throwable ignored) { }
        if (ftp().size(P_CFG) <= 0) {
            ftp().put(P_CFG, prefs.toJson().getBytes("UTF-8"));
        }
    }

    /**
     * 首次部署收尾（守护进程不在线时调用）：尽量用 FTP 自动完成「转正 + 赋权限 + 可能的执行」。
     * 返回 true = 已全自动拉起（真免 shell）；false = 还需用户在 shell 里执行一条命令。
     */
    public boolean finalizeInstall() {
        StringBuilder d = new StringBuilder();
        lastChmodOK = false;
        // 1) 转正：p7assist.new -> p7assist（FTP 改名；失败不阻断，脚本会自己兜底）
        try {
            if (ftp().size(P_NEW) > 0) {
                if (ftp().size(P_BIN) > 0) ftp().delete(P_BIN);
                boolean ok = ftp().rename(P_NEW, P_BIN);
                d.append("FTP 转正 ").append(ok ? "成功" : "失败(交给脚本)").append("\n");
            }
        } catch (Throwable t) {
            d.append("FTP 转正异常 ").append(t).append("\n");
        }

        // 2) 管理通道 30510：先直连探活；不通就走「车机 shell 侧 nc 中继」。
        //    外部实测：部分固件上普通 App 直连会「连得上但返回 0 字节」，
        //    而历史首次部署中由 adb shell(uid=shell) 起的 busybox nc 每次都有响应。
        //    注意：本方法必须在后台线程调用，主线程会被 NetworkOnMainThreadException 拦下。
        // 末尾 echo 保证管理服务一定有 stdout 返回（p7boot.sh 自身输出全写进了日志文件）
        String boot = "sh /data/p7assist/p7boot.sh; echo P7BOOT_OK";
        String rpcHost = prefs.host;
        int rpcPort = IcRpc.IC_RPC_PORT;
        IcRelay relay = null;
        boolean reachable = false;

        try {
            String probe = IcRpc.execVia(rpcHost, rpcPort, "echo IC_OK");
            reachable = probe != null && probe.contains("IC_OK");
            d.append("30510 直连 ").append(reachable ? "OK" : "返回 0 字节/无 IC_OK").append("\n");
        } catch (Throwable t) {
            d.append("30510 直连 ").append(t.getClass().getSimpleName()).append(" ")
                    .append(t.getMessage()).append("\n");
        }

        if (!reachable) {
            try {
                relay = new IcRelay(ctx, prefs.host);
                relay.start();
                d.append("已起车机 shell 中继 :").append(IcRelay.PORT).append("\n");
                for (String h : relay.loopbackHosts()) {
                    try {
                        String p = IcRpc.execVia(h, IcRelay.PORT, "echo IC_OK");
                        if (p != null && p.contains("IC_OK")) {
                            rpcHost = h;
                            rpcPort = IcRelay.PORT;
                            reachable = true;
                            d.append("中继探活 OK (").append(h).append(")\n");
                            break;
                        }
                    } catch (Throwable ignored) { }
                }
                if (!reachable) d.append("中继探活 无应答\n");
            } catch (Throwable t) {
                d.append("中继建立失败 ").append(t.getMessage()).append("\n");
            }
        }

        if (reachable) {
            try {
                // nc -e 每接受一个连接就退出、由 while 重启监听，探活后留一点时间再发部署命令
                if (relay != null) {
                    try { Thread.sleep(400); } catch (Throwable ignored) { }
                }
                String out = IcRpc.execVia(rpcHost, rpcPort, boot);
                lastChmodOK = true;
                d.append("30510 执行(").append(rpcHost).append(") ")
                        .append(out == null ? "(无输出)" : out.trim()).append("\n");
                if (waitDaemon(10000)) {
                    lastDiag = d.toString();
                    if (relay != null) relay.stop();
                    return true;
                }
                d.append("守护进程未就绪\n");
            } catch (Throwable t) {
                d.append("30510 执行异常 ").append(t.getClass().getSimpleName())
                        .append(" ").append(t.getMessage()).append("\n");
            }
        }
        if (relay != null) relay.stop();

        // 3) 实车结论：该仪表 FTP 对 SITE HELP 一律回 500，SITE CHMOD / SITE EXEC 都不支持。
        //    这里只做探测记录，不再把它们的返回值当作「部署成功」的依据。
        boolean chmodOk = true;
        for (String f : new String[]{P_BIN, P_CTL, P_BOOT, P_WATCH, P_INSTALL, P_UNINSTALL}) {
            if (!ftp().chmod(0755, f)) { chmodOk = false; break; }
        }
        lastChmodOK = chmodOk;
        d.append("SITE CHMOD ").append(chmodOk ? "支持" : "不支持(该固件预期)").append("\n");
        String r = ftp().siteExec(boot);
        d.append("SITE EXEC ").append(r.length() == 0 ? "不支持" : r.trim()).append("\n");
        d.append("→ 30510 直连与 shell 中继都不通，只能在仪表 shell 里执行那条命令\n");
        lastDiag = d.toString();
        return probeAlive(1500);
    }

    /**
     * 判断守护进程是否活着：不看绝对时间戳，只看 status.json 是否被持续改写。
     * 仪表 RTC 不走（实车重启后时钟停在 2019），它写的 ts 与车机时间不可比，
     * 用 System.currentTimeMillis()-ts 会同时产生「假在线」（ts 偏大，差值为负）和
     * 「假离线」（ts 偏小，差值巨大）。间隔采样两次，ts 变化即说明进程在写。
     */
    /**
     * 一键卸载：把仪表端还原成出厂状态（停进程 → 移除开机自启 → 删除 /data/p7assist）。
     *
     * 顺序不能颠倒：
     *   1. 先杀看门狗 p7watch.sh —— 否则它几秒内就会把 daemon 拉回来；
     *   2. 再杀 daemon —— 运行中的二进制即使文件被删也会继续占着内存，画面不会消失；
     *   3. 最后才删目录 + 移除 rc.local 自启行。
     *
     * 成功判据是仪表侧回显 UNINSTALL_OK（即删除后目录确实不存在）。
     * 必须在后台线程调用（走 30510 socket / 中继）。
     */
    public boolean uninstall(StringBuilder diag) {
        StringBuilder d = new StringBuilder();
        String cmd = "for p in $(ps | grep 'p7watch.sh' | grep -v grep | awk '{print $1}'); do kill -9 $p 2>/dev/null; done; "
                + "for p in $(pidof p7assist); do kill -9 $p 2>/dev/null; done; "
                + "sleep 1; "
                + "for p in $(pidof p7assist); do kill -9 $p 2>/dev/null; done; "
                // 关键：kill -9 是 SIGKILL，daemon 里的信号处理（清零 fb1 + FBIOBLANK 关层）
                // 根本没机会执行，前景层最后一帧会一直留在屏幕上，必须重启仪表才消失。
                // 进程此刻已停、没人再重画，这里显式跑一次 cleanup 清屏并关闭前景层。
                + "if [ -x /data/p7assist/p7assist ]; then /data/p7assist/p7assist cleanup >/dev/null 2>&1 || true; fi; "
                + "sleep 1; "
                + "sh /data/p7assist/uninstall-autostart.sh >/dev/null 2>&1 || true; "
                + "rm -rf /data/p7assist; "
                + "if [ -d /data/p7assist ]; then echo STILL_THERE; else echo UNINSTALL_OK; fi";

        String out = null;
        try {
            out = IcRpc.execVia(prefs.host, IcRpc.IC_RPC_PORT, cmd);
        } catch (Throwable t) {
            d.append("30510 直连失败: ").append(t.getMessage()).append("\n");
        }
        if (out == null || !out.contains("UNINSTALL_OK")) {
            IcRelay relay = null;
            try {
                relay = new IcRelay(ctx, prefs.host);
                relay.start();
                for (String h : relay.loopbackHosts()) {
                    try {
                        String r = IcRpc.execVia(h, IcRelay.PORT, cmd);
                        if (r != null && r.contains("UNINSTALL_OK")) {
                            out = r;
                            break;
                        }
                    } catch (Throwable ignored) {
                    }
                }
            } catch (Throwable t) {
                d.append("中继失败: ").append(t.getMessage()).append("\n");
            } finally {
                if (relay != null) {
                    try { relay.stop(); } catch (Throwable ignored) { }
                }
            }
        }
        boolean ok = out != null && out.contains("UNINSTALL_OK");
        if (ok) {
            d.append("已停止仪表进程并删除 /data/p7assist\n");
            d.append("已移除开机自启（rc.local）\n");
            reset();
        } else {
            d.append("未能确认卸载，仪表返回: ")
                    .append(out == null ? "(无响应)" : out.trim()).append("\n");
        }
        if (diag != null) diag.append(d);
        return ok;
    }

    /**
     * 彻底清理：仪表侧（原子、可复核）+ 车机侧残留。
     *
     * 与 {@link #uninstall} 的分工：uninstall 只保证「进程停 + 目录删 + 自启去掉」；
     * 这里在此之上补四件事，都是在实车上踩过坑才加上的：
     *   1. 优雅停（p7assistctl stop）并校验 fb1 是否真的全零，kill -9 会留残影；
     *   2. 删目录走「同分区 mv → sync → rm -rf」，rename 原子，不会留半个目录；
     *   3. rc.local 用原厂备份原子还原，并清掉 /etc/rc.d 里累积的冗余 .bak；
     *   4. 顺带清掉车机 /data/local/tmp 的实验文件和 Download 里的测试包。
     *
     * 仪表侧失败不影响车机侧，两边的结论都会写进 diag。必须在后台线程调用。
     */
    public boolean fullCleanup(StringBuilder diag) {
        StringBuilder d = new StringBuilder();
        boolean ok = false;
        lastHostCleanOk = false;
        try {
            ok = cleanupInstrument(d);
        } catch (Throwable t) {
            d.append("仪表清理异常: ").append(t).append("\n");
        }
        try {
            cleanupHost(d);
        } catch (Throwable t) {
            d.append("车机清理异常: ").append(t).append("\n");
        }
        if (diag != null) diag.append(d);
        return ok;
    }

    /** Maintenance UI entry: never remove center-screen downloads or temporary files. */
    boolean cleanupInstrumentOnly(StringBuilder diag) {
        return cleanupInstrument(diag);
    }

    /**
     * 仪表侧清理：FTP 传脚本 → 30510 只发一条短命令启动 → FTP 轮询结果。
     *
     * 为什么这样拆：30510 在实车上经常「连得上但零响应」，长命令半途断掉会留下
     * 半截状态；把动作放进脚本、用 setsid 脱离会话后，连接断不断都不影响执行，
     * 结论走 result.txt 由 FTP 读，不依赖 RPC 回包。
     */
    private boolean cleanupInstrument(StringBuilder d) {
        // 脚本目录优先用隐藏名；个别 FTP 拒绝点目录时退到普通目录。
        // 脚本自己用 dirname $0 定位 result.txt，所以给哪个目录它都能对上。
        String dir = null;
        for (String cand : new String[]{".p7cleanup", "p7cleanup_tmp"}) {
            try {
                ftp().mkdir(cand);
                ftp().put(cand + "/full-cleanup.sh", readAsset("full-cleanup.sh"));
                // 原厂 rc.local 内置副本：设备上那份备份可能被 install-autostart.sh
                // 每次开机 cp 出新的、RTC 撞名后被覆盖，所以不能只依赖设备
                ftp().put(cand + "/rc.local.factory", readAsset("rc.local.factory"));
                dir = cand;
                break;
            } catch (Throwable t) {
                d.append("上传到 ").append(cand).append(" 失败: ").append(t.getMessage()).append("\n");
                // 上一条连接可能已经断了，换候选目录时必须换一条新连接，否则连 MKD 都发不出去
                reset();
            }
        }
        if (dir == null) {
            d.append("清理脚本上传失败\n");
            return false;
        }

        final String base = "/data/" + dir;
        final String resultPath = base + "/result.txt";
        try {
            String launch = "rm -f " + resultPath + "; "
                    + "setsid sh " + base + "/full-cleanup.sh </dev/null >/dev/null 2>&1 & "
                    + "echo CLEAN_STARTED";
            String r = execViaInstrument(launch, d);
            if (r == null || !r.contains("CLEAN_STARTED")) {
                d.append("清理脚本未能启动（管理通道无响应）\n");
                return false;
            }

            String res = null;
            long end = System.currentTimeMillis() + CLEANUP_WAIT_MS;
            int turn = 0;
            while (System.currentTimeMillis() < end) {
                // 主路径用 30510 直接 cat：这台仪表的 FTP 对 SIZE 支持不可靠，
                // 而且控制连接一旦半死，get/SIZE 都会卡到超时，读回执不能用它当主路。
                String s = null;
                try {
                    s = IcRpc.execVia(prefs.host, IcRpc.IC_RPC_PORT,
                            "cat " + resultPath + " 2>/dev/null");
                } catch (Throwable ignored) { }
                if (s != null && (s.contains("CLEANUP_OK") || s.contains("CLEANUP_PARTIAL"))) {
                    res = s;
                    break;
                }
                // 每 5 轮兜底试一次 FTP，避免 30510 恰好不通时彻底读不到
                if (turn % 5 == 4) {
                    try {
                        byte[] b = ftp().get(resultPath);
                        String fs = b == null ? "" : new String(b, "UTF-8");
                        if (fs.contains("CLEANUP_OK") || fs.contains("CLEANUP_PARTIAL")) {
                            res = fs;
                            break;
                        }
                    } catch (Throwable t) {
                        reset();
                    }
                }
                turn++;
                try { Thread.sleep(700); } catch (Throwable ignored) { }
            }
            if (res == null) {
                // 结果文件没取到不代表没清干净：直接问仪表现在是什么状态
                Boolean clean = verifyCleanState(d);
                if (clean != null && clean) {
                    d.append("结果文件未取到，按仪表实际状态判定：已清理\n");
                    return true;
                }
                d.append("等待清理结果超时\n");
                return false;
            }
            d.append(res.trim()).append("\n");
            // 结论要求：出现 CLEANUP_OK，且没有任何一步报 FAIL（WARN 允许，但会留在清单里）
            return res.contains("CLEANUP_OK") && !res.contains("STATUS=FAIL");
        } finally {
            // 成功、超时、异常都不把脚本和 result.txt 留在仪表上；失败就换连接重试
            for (int k = 0; k < 3; k++) {
                String rm = execViaInstrument("rm -rf /data/.p7cleanup /data/p7cleanup_tmp && echo RM_OK",
                        new StringBuilder());
                if (rm != null && rm.contains("RM_OK")) break;
                reset();
            }
            reset();
        }
    }

    /**
     * 兜底复核：result.txt 读不到时，直接查仪表真实状态。
     * 返回 null 表示通道不通、判断不了。
     */
    private Boolean verifyCleanState(StringBuilder d) {
        String cmd = "echo -n 'DIR='; "
                + "if [ -d /data/p7assist ]; then echo STILL; else echo GONE; fi; "
                + "echo -n 'PROC='; "
                + "if [ -n \"$(pidof p7assist)\" ]; then echo ALIVE; else echo NONE; fi; "
                + "echo -n 'RC='; md5sum /etc/rc.d/rc.local 2>/dev/null | cut -d' ' -f1; "
                + "if grep -qE ' / [a-z0-9]+ ro' /proc/mounts; then echo 'RO=YES'; else echo 'RO=NO'; fi";
        String out = execViaInstrument(cmd, d);
        if (out == null || out.trim().length() == 0) return null;
        d.append(out.trim()).append("\n");
        return out.contains("DIR=GONE") && out.contains("PROC=NONE")
                && out.contains("RC=bb38dcb1abdce5a5b330c36ae731e45c")
                && out.contains("RO=YES");
    }

    /** 车机侧残留：/data/local/tmp 白名单外清空；Download 只留最新一个回滚包 */
    private void cleanupHost(StringBuilder d) {
        String tmp = "T=/data/local/tmp; mkdir -p $T/.p7trash; "
                + "for f in \"$T\"/* \"$T\"/.[!.]*; do b=${f##*/}; "
                + "case \"$b\" in adbkey|adbkey.pub|.studio|bin.mt.plus|shizuku|dalvik-cache"
                + "|p7volt.jar|p7bsd.jar|p7bsd.state|.p7trash) continue;; esac; "
                + "[ -e \"$f\" ] || continue; mv \"$f\" \"$T/.p7trash/\" 2>/dev/null; done; "
                + "sync; rm -rf \"$T/.p7trash\"; echo TMP_OK";
        String dl = "D=/sdcard/Download; mkdir -p /sdcard/.p7trash; "
                + "KEEP=$(ls -t $D/P7ClusterAssist_*.apk 2>/dev/null | head -1); "
                + "for f in $D/P7ClusterAssist_*.apk $D/p7assist-*.apk $D/P7Assist-*.apk "
                + "$D/P7Assistant_*.apk $D/P7_ViewAssist*.apk $D/P7_lyric*.apk $D/P7_v*.apk "
                + "$D/diplay-*.apk $D/opultra-*.apk $D/ICCast*.apk $D/p7v*.apk $D/lyric*.apk "
                + "$D/P7test_*.apk $D/仪表*.apk; do "
                + "[ \"$f\" = \"$KEEP\" ] && continue; [ -f \"$f\" ] || continue; "
                + "mv \"$f\" /sdcard/.p7trash/ 2>/dev/null; done; "
                + "sync; rm -rf /sdcard/.p7trash; echo DL_OK";
        boolean a = hostCmd(d, "清 /data/local/tmp", tmp, "TMP_OK");
        boolean b = hostCmd(d, "清 Download 测试包", dl, "DL_OK");
        lastHostCleanOk = a && b;
    }

    private boolean hostCmd(StringBuilder d, String label, String cmd, String token) {
        try {
            String r = LocalAdb.shell(ctx, cmd, 40000);
            if (r != null && r.contains(token)) {
                d.append(label).append("：完成\n");
                return true;
            }
            d.append(label).append("：未确认（").append(r == null ? "无输出" : r.trim()).append("）\n");
            return false;
        } catch (Throwable t) {
            d.append(label).append(" 失败：").append(t.getMessage()).append("\n");
            return false;
        }
    }

    /**
     * 发一条命令到仪表的 30510：先直连，失败再走车机 shell 中继。
     * 返回 null 表示两条路都没拿到非空回包。
     */
    private String execViaInstrument(String cmd, StringBuilder d) {
        try {
            String r = IcRpc.execVia(prefs.host, IcRpc.IC_RPC_PORT, cmd);
            if (r != null && r.length() > 0) return r;
            d.append("30510 直连无回包\n");
        } catch (Throwable t) {
            d.append("30510 直连失败: ").append(t.getMessage()).append("\n");
        }
        IcRelay relay = null;
        try {
            relay = new IcRelay(ctx, prefs.host);
            relay.start();
            for (String h : relay.loopbackHosts()) {
                try {
                    String r = IcRpc.execVia(h, IcRelay.PORT, cmd);
                    if (r != null && r.length() > 0) return r;
                } catch (Throwable ignored) { }
            }
            d.append("中继无回包\n");
        } catch (Throwable t) {
            d.append("中继失败: ").append(t.getMessage()).append("\n");
        } finally {
            if (relay != null) {
                try { relay.stop(); } catch (Throwable ignored) { }
            }
        }
        return null;
    }

    public boolean probeAlive(int timeoutMs) {
        long last = Long.MIN_VALUE;
        long end = System.currentTimeMillis() + timeoutMs;
        while (System.currentTimeMillis() < end) {
            try {
                long ts = status().optLong("ts", 0);
                if (last != Long.MIN_VALUE && ts != last) return true;
                last = ts;
            } catch (Throwable ignored) { }
            try { Thread.sleep(1200); } catch (Throwable ignored) { }
        }
        return false;
    }

    private boolean waitDaemon(int timeoutMs) {
        return probeAlive(timeoutMs);
    }

    /** 兼容旧调用：只表示 status.json 存在，不再用于判定存活（存活请用 probeAlive） */
    public boolean daemonAlive(JSONObject st) {
        return st != null && st.optLong("ts", 0) > 0;
    }

    public byte[] readAsset(String name) throws Exception {
        InputStream in = ctx.getAssets().open(name);
        ByteArrayOutputStream b = new ByteArrayOutputStream();
        byte[] buf = new byte[8192];
        int n;
        while ((n = in.read(buf)) > 0) b.write(buf, 0, n);
        in.close();
        return b.toByteArray();
    }

    /** 读取 asset 的大小（字节），用于判断是否与远端一致、避免重复上传大文件 */
    public long assetsSize(String name) throws Exception {
        InputStream in = ctx.getAssets().open(name);
        long n = 0;
        byte[] buf = new byte[8192];
        int r;
        while ((r = in.read(buf)) > 0) n += r;
        in.close();
        return n;
    }

    public File assetToFile(String asset, String name) throws Exception {
        byte[] b = readAsset(asset);
        File f = new File(ctx.getCacheDir(), name);
        java.io.FileOutputStream o = new java.io.FileOutputStream(f);
        o.write(b);
        o.flush();
        o.close();
        return f;
    }

    /** 读回仪表上的二进制算 md5（3.8MB，几秒钟），用于校验部署是否完整 */
    public String remoteBinaryMd5() throws Exception {
        byte[] b = ftp().get(P_BIN);
        java.security.MessageDigest md = java.security.MessageDigest.getInstance("MD5");
        byte[] d = md.digest(b);
        StringBuilder sb = new StringBuilder();
        for (byte x : d) sb.append(String.format("%02x", x));
        return sb.toString();
    }

    public long remoteBinarySize() {
        return ftp().size(P_BIN);
    }

    /** p7boot.sh 每次执行都会追加一行；有内容 = 程序确实被拉起过，不是「文件躺在里面」 */
    public long remoteBootLogSize() {
        return ftp().size(P_BOOTLOG);
    }

    public long remoteStatusSize() {
        return ftp().size(P_STATUS);
    }

    /** 字体是否已部署到位（按大小判断，8.6M 大文件不做 md5 以免拖慢校验） */
    public boolean remoteFontOk() {
        try {
            long want = assetsSize("Alibaba-PuHuiTi-Regular.ttf");
            long got = ftp().size(P_FONTS);
            return got == want;
        } catch (Throwable t) {
            return false;
        }
    }

    public String localBinaryMd5() {
        try {
            byte[] b = readAsset("p7assist");
            java.security.MessageDigest md = java.security.MessageDigest.getInstance("MD5");
            byte[] d = md.digest(b);
            StringBuilder sb = new StringBuilder();
            for (byte x : d) sb.append(String.format("%02x", x));
            return sb.toString();
        } catch (Throwable t) {
            return "?";
        }
    }
}
