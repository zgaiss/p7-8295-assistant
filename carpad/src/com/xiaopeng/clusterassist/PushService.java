package com.xiaopeng.clusterassist;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.location.Location;
import android.location.LocationListener;
import android.location.LocationManager;
import android.content.res.Configuration;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.provider.Settings;
import android.util.Log;

/**
 * 数据桥：把车机侧才有的数据（12V 电压、导航余量、日夜、歌词、盲区、红绿灯）
 * 持续推给仪表。
 *
 * 两个通道，优先长连接（{@link IcLink}，HTTP :9003，只走内存）：
 *   - 在线：ext 直接进仪表内存，status 由状态流回推，两边都不碰 eMMC；
 *   - 不在线：退回原来的 ext.json / status.json 文件通道（旧仪表也还能用）。
 * 车机不在时这些字段按 TTL 自动失效。
 */
public class PushService extends Service {
    public static final String CH_ID = "p7bridge";
    public static volatile boolean running = false;
    public static volatile String lastInfo = "未开始";

    /** 慢数据（电压/胎压/车内温度）的兜底节拍：常驻代理没起来时要起一次性探针（0.95 秒/次），
     *  只能 10 秒一轮。盲区走独立的常驻探针 + 变化即推，不受这个间隔影响。 */
    private static final int INTERVAL_MS = 10000;
    /** 常驻代理在线时的节拍：一次快照 1~5ms，1 秒一轮就能把电压/胎压/车内温度压到亚秒级。
     *  内容没变时 doPush 内部本来就会去重，不会每秒都发。 */
    private static final int INTERVAL_FAST_MS = 1000;

    private Handler handler;
    private Prefs prefs;
    private Deploy deploy;
    private Runnable tick;
    private long lastPush;
    /** 海拔（m）：GPS 高程 + α=0.25 低通，NaN=无效。经 ext.altM 走长连接推仪表。 */
    static volatile double altM = Double.NaN;
    /** 参与定位的卫星数（GPS extras 里的 satellites，-1=未知） */
    static volatile int satN = -1;
    private static volatile long altAt = 0;
    private LocationManager lm;
    private LocationListener locListener;
    /** 当前运行实例，供 App 侧授权后直接补注册（不用重启服务） */
    private static volatile PushService inst;
    /** 上一次"自愈重注册"的时刻，避免每秒都去 remove/request */
    private static volatile long lastAltRetry = 0;
    /** 上车自动重启红绿灯：屏幕点亮广播接收器 + 冷却，避免频繁唤醒时反复杀进程 */
    private BroadcastReceiver screenOnReceiver;
    private static final long TL_RESTART_COOLDOWN_MS = 30 * 60 * 1000L;
    private long lastTlRestartAt = 0;
    /** 上一次读到的好电压（探测偶尔失败时沿用，避免画面上的电瓶数字闪没） */
    private static volatile Float lastGoodVolt;
    private static volatile long lastVoltAt;
    /** 上一次读到的车内温度（℃，探测偶尔失败时沿用） */
    private static volatile Float lastGoodCabin;
    private static volatile long lastCabinAt;
    /** 上一次读到的高精度四轮胎压（bar） */
    private static volatile float[] lastGoodTpms;
    private static volatile long lastTpmsAt;
    /** 上一次读到的盲区 [左,右]（探测偶尔失败时沿用） */
    private static volatile int[] lastGoodBsd;
    private static volatile long lastBsdAt;
    /** 上一次推送的歌词行，用来判断是否需要立刻重推 */
    private String lastLyricCore = "";
    /** 歌词轮询：400ms 一次（只读 MediaSession，很轻），换行才触发一次推送。
     *  之前 1 秒一次，歌词行切换最多晚 1 秒；降到 400ms 让当前行跟得更紧。 */
    private final Runnable lyricTick = new Runnable() {
        @Override public void run() {
            try {
                maybeGrantNotif(); // 通知使用权掉了就自动补（一分钟最多一次）
                if (prefs != null && prefs.lyric) {
                    LyricSource.poll(PushService.this);
                    // 播放/暂停翻转也必须立刻推：否则要等 10s 慢循环，
                    // 仪表上的歌词会在暂停后滞留（恢复播放后也要等 10s 才回来）。
                    String core = LyricSource.cur + "\u0001" + LyricSource.next
                            + "\u0001" + (LyricSource.playing ? "1" : "0");
                    if (!core.equals(lastLyricCore)) {
                        lastLyricCore = core;
                        doPush(true); // 歌词换行：跳过 adb 轮询，用缓存值快速推送，降低当前行延迟
                    }
                }
            } catch (Throwable t) {
                android.util.Log.w("P7Lyric", "歌词轮询异常: " + t);
            }
            handler.postDelayed(this, 400);
        }
    };

    /**
     * 红绿灯轮询：有相位时 500ms、无相位 2s。
     *
     * 只读一个日志文件的尾部（一次 shell 往返），比常驻探针轻得多；相位变化才推送，
     * 秒数由仪表端按 ext.json 的 mtime 本地走，车机不需要每秒写盘。
     */
    private volatile boolean tlBusy;
    private long tlLogAt;
    private final Runnable tlTick = new Runnable() {
        @Override public void run() {
            int next = 2000;
            try {
                // 开关切到模拟时立刻清掉真实相位，切回来时下一轮重新读日志
                TlSource.setDemo(prefs != null && prefs.tl && prefs.tlDemo);
                if (prefs != null && prefs.tl && prefs.bridge && prefs.master && !tlBusy) {
                    tlBusy = true;
                    new Thread(new Runnable() {
                        @Override public void run() {
                            try {
                                long t0 = System.currentTimeMillis();
                                // 常驻代理能读同一份日志文件：走环回（~2ms），失败再退回 adb
                                String text = CarProbe.logText("tl");
                                boolean viaAgent = text != null;
                                boolean changed = viaAgent
                                        ? TlSource.pollText(text)
                                        : TlSource.poll(PushService.this);
                                long ms = System.currentTimeMillis() - t0;
                                long now = System.currentTimeMillis();
                                if (now - tlLogAt >= 30000) {
                                    tlLogAt = now;
                                    Log.i("P7TL", "poll " + ms + "ms via="
                                            + (viaAgent ? "agent" : "adb")
                                            + " active=" + TlSource.active() + " changed=" + changed);
                                }
                                if (changed) doPush(true);
                            } catch (Throwable t) {
                                Log.w("P7TL", "红绿灯轮询异常: " + t);
                            } finally {
                                tlBusy = false;
                            }
                        }
                    }).start();
                }
                if (prefs != null && prefs.tl) {
                    next = TlSource.active() ? 250 : 2000;
                }
            } catch (Throwable t) {
                Log.w("P7TL", "红绿灯 tick 异常: " + t);
            }
            handler.postDelayed(this, next);
        }
    };

    /**
     * 导航轮询：1 秒一次，值变了立刻推。
     *
     * 原来导航搭在 10 秒慢循环上（和电压/胎压同一条 adb 路径），导航卡片最多晚 10 秒。
     * 现在慢循环只剩"兜底"，导航走这条快通道：一次 logcat -t 400（空导航时约 10~20ms），
     * 只拉最近几秒，够拿到最新里程/时间/到达时间。
     */
    private volatile boolean navBusy;
    private String lastNavCore = "";
    private long navLogAt;
    private final Runnable navTick = new Runnable() {
        @Override public void run() {
            try {
                if (prefs != null && prefs.nav && prefs.bridge && prefs.master && !navBusy) {
                    navBusy = true;
                    new Thread(new Runnable() {
                        @Override public void run() {
                            try {
                                long t0 = System.currentTimeMillis();
                                boolean any;
                                // 常驻代理由一条常驻 logcat 喂数据；代理不在时退回自己起 logcat
                                String text = CarProbe.logText("nav");
                                if (text != null) {
                                    any = NavSource.pollText(text);
                                } else {
                                    AdbClient adb = LocalAdb.ensure(PushService.this);
                                    if (adb == null) return;
                                    any = NavSource.pollFast(adb);
                                }
                                long ms = System.currentTimeMillis() - t0;
                                if (any) {
                                    String core = Math.round(NavSource.distM) + "|"
                                            + Math.round(NavSource.timeS) + "|" + NavSource.arrive;
                                    if (!core.equals(lastNavCore)) {
                                        lastNavCore = core;
                                        doPush(true); // 只推缓存值，跳过 adb；导航值已在 NavSource 里
                                    }
                                }
                                long now = System.currentTimeMillis();
                                if (now - navLogAt >= 30000) {
                                    navLogAt = now;
                                    Log.i("P7Nav", "poll " + ms + "ms fresh=" + NavSource.fresh()
                                            + " dist=" + Math.round(NavSource.distM)
                                            + " time=" + Math.round(NavSource.timeS));
                                }
                            } catch (Throwable t) {
                                Log.w("P7Nav", "导航轮询异常: " + t);
                            } finally {
                                navBusy = false;
                            }
                        }
                    }).start();
                }
            } catch (Throwable t) {
                Log.w("P7Nav", "导航 tick 异常: " + t);
            }
            handler.postDelayed(this, 500);
        }
    };

    // 车机逐帧投帧通道（chgAnimTick / ChargeAnim）已于 2026-11-20 移除。
    //
    // 原因：充电动画现在只走仪表本地播放器（p7videoplay 读 charge.pack 本地播）。
    // 保留这条降级通道的后果是——播放器坏了、资源没到位时，画面还在动，
    // 只是慢到 11fps，人根本看不出"播放器已经失效"，只会觉得"有点卡"。
    // 用户的明确要求是：失效就回原厂界面，让问题暴露出来。
    // 所以这里不再有任何推帧逻辑，仪表没收到帧就不接管充电页。

    /** 盲区快速轮询：200ms 一次读常驻探针缓存（近零延迟），变化立即推送 */
    private final Runnable bsdTick = new Runnable() {
        @Override public void run() {
            // 必须兜住异常：这里一旦抛出，postDelayed 就不会再执行，盲区轮询会永久停掉
            try {
                if (prefs != null && prefs.bsd) {
                    LocalAdb.startBsdMonitor(PushService.this); // 确保常驻探针在跑
                    int[] cur = LocalAdb.readBsd();
                    if (cur != null) {
                        boolean changed = lastGoodBsd == null
                                || cur[0] != lastGoodBsd[0] || cur[1] != lastGoodBsd[1];
                        if (changed) {
                            lastGoodBsd = cur;
                            lastBsdAt = System.currentTimeMillis();
                            doPush(true); // 盲区变化：跳过 adb（bsd 用常驻探针值，其余用缓存）
                        } else {
                            lastBsdAt = System.currentTimeMillis();
                        }
                    }
                }
            } catch (Throwable t) {
                android.util.Log.w("P7Bsd", "盲区轮询异常: " + t);
            }
            handler.postDelayed(this, 50);
        }
    };

    @Override
    public void onCreate() {
        super.onCreate();
        inst = this;
        running = true;
        handler = new Handler(Looper.getMainLooper());
        prefs = Prefs.load(this);
        deploy = new Deploy(this, prefs);
        createChannel();
        startForeground(1, buildNotification("数据桥启动中…"));

        tick = new Runnable() {
            @Override public void run() {
                doPush();
                // 动态续航选了「车机近百公里平均能耗」：确保后台取数线程在跑（车机一直有值，
                // 长连接断开/取不到时由仪表按 ext 过期自动退回本地平均能耗）。
                if (prefs != null && prefs.dynRange && prefs.dynCar100) DynEnergy.start(PushService.this);
                // 海拔自愈：altAt 只在真正拿到定位时更新。超过 60 秒没有新定位，
                // 说明监听丢了（先启动后授权 / provider 被系统回收 / 权限被改），
                // 重新注册一次；同时限频 60 秒，别每次 tick 都 remove/request。
                long now = System.currentTimeMillis();
                // 间隔取 15s：GPS 冷启动（尤其地库出来）常要 1~3 分钟才出星，
                // 原来 60s 一档要等到第三轮才有数据，车主体感就是"不点 App 不出来"。
                if (now - altAt > 15000 && now - lastAltRetry > 15000) {
                    lastAltRetry = now;
                    Log.i("P7Alt", "15s 无定位数据，重新注册 GPS 监听");
                    startAltUpdates();
                }
                // 代理在线时用 1 秒节拍（快照只要 1~5ms）；代理不在就回到 10 秒，
                // 避免每秒起一个 0.95 秒的一次性探针。
                handler.postDelayed(this, CarProbe.fresh() ? INTERVAL_FAST_MS : INTERVAL_MS);
            }
        };
        handler.post(tick);
        handler.post(lyricTick);
        handler.post(bsdTick);
        handler.post(navTick);
        handler.post(tlTick);
        maybeGrantNotif();
        // 每次上车自动重启红绿灯 App：车机开机（服务启动）执行一次；
        // 之后屏幕点亮（休眠唤醒 = 上车）再执行，带 30 分钟冷却防抖。
        autoRestartTlIfEnabled();
        registerScreenOnReceiver();
        startAltUpdates();
        // 启动 15 秒后做一次仪表端版本自检：APK 覆盖升级只会换车机端代码，
        // 仪表端 /data/p7assist/p7assist 还是老二进制，两边功能会不一致
        // （比如新加的盲区兜底、DBus 双源修复都不会生效）。这里自动补一次。
        handler.postDelayed(new Runnable() {
            @Override public void run() {
                checkClusterVersion();
            }
        }, 15000);
    }

    /**
     * 海拔：LocationManager 取 GPS 高程（Location.getAltitude）。
     *
     * 为什么不用 CarProperty：本车无 IMU_UBXPVT1(0x21613603，实测 err=14)，
     * SCU_LOCAT_DATA / IMU_SCULOCAT_CARSPEED 也不带可直接用的海拔；而 GPS 定位正常
     * （dumpsys location 实测 alt=-2.0 / 19 星）。所以直接读定位。
     *
     * 需要 ACCESS_FINE_LOCATION：首次用 adb pm grant 一次，之后沿用。
     * 1Hz 采样 + α=0.25 低通（与参考实现一致，抖动 ±3~5m 不会让刻度带乱跳）。
     */
    /**
     * 注册 GPS 监听。**幂等**，可以在任意时刻重复调用。
     *
     * 原来的实现只在 onCreate 跑一次，无权限时 requestLocationUpdates 抛
     * SecurityException 被 catch 吞掉，之后即使授权也不会再注册——
     * 表现就是"先启动数据桥、后给定位权限"的车上永远没有海拔，
     * 必须手动重启数据桥（或点开 App）才有数据（2026-12-09 车主反馈）。
     * 现在：无权限直接返回不抛异常；有权限时先 remove 再 request，重复调用安全。
     */
    private void startAltUpdates() {
        try {
            if (lm == null) lm = (LocationManager) getSystemService(Context.LOCATION_SERVICE);
            if (lm == null) return;
            if (android.os.Build.VERSION.SDK_INT >= 23
                    && checkSelfPermission(android.Manifest.permission.ACCESS_FINE_LOCATION)
                    != android.content.pm.PackageManager.PERMISSION_GRANTED) {
                Log.i("P7Alt", "尚无定位权限，等授权后自动补注册");
                return;
            }
            if (locListener == null) {
                locListener = new LocationListener() {
                    @Override public void onLocationChanged(Location loc) {
                        applyAlt(loc);
                    }
                    @Override public void onStatusChanged(String p, int s, android.os.Bundle e) { }
                    @Override public void onProviderEnabled(String p) { }
                    @Override public void onProviderDisabled(String p) { }
                };
            }
            // remove 之后 request：重复调用不会叠加监听，也不会因为已注册而静默失效
            lm.removeUpdates(locListener);
            lm.requestLocationUpdates(LocationManager.GPS_PROVIDER, 1000, 0, locListener, Looper.getMainLooper());
            // 先取一次最后已知位置，避免刚注册时长时间没有数据
            Location last = lm.getLastKnownLocation(LocationManager.GPS_PROVIDER);
            applyAlt(last);
        } catch (Throwable t) {
            Log.w("P7Alt", "定位不可用: " + t);
        }
    }

    /**
     * 供 App 侧在拿到定位权限后调用：立即补注册 GPS，不需要重启数据桥。
     * 服务没在跑时什么都不做（下次 onCreate 自己会注册）。
     */
    public static void refreshAlt() {
        PushService s = inst;
        if (s != null) s.startAltUpdates();
    }

    private static int altDiag = 0;

    private static void applyAlt(Location loc) {
        if (loc == null) return;
        double a = loc.getAltitude();
        boolean hasAlt = loc.hasAltitude();
        // 前 5 个样本打全量信息：本车 GNSS 走 vendor HAL，hasAltitude 标志位
        // 实测不可靠（dumpsys 有 alt 但标志位可能没置），必须看清再判。
        if (altDiag < 5) {
            altDiag++;
            Log.i("P7Alt", String.format(java.util.Locale.ROOT,
                    "sample hasAlt=%b alt=%.2f acc=%.1f extra=%s",
                    hasAlt, a, loc.getAccuracy(),
                    loc.getExtras() == null ? "null" : loc.getExtras().keySet().toString()));
        }
        // 卫星数：本车 GNSS extras 里是 "satellites"（int），顺带取出来给仪表显示
        android.os.Bundle ex = loc.getExtras();
        if (ex != null && ex.containsKey("satellites")) {
            int n = ex.getInt("satellites", -1);
            if (n >= 0) satN = n;
        }
        if (Double.isNaN(a) || a < -500 || a > 9000) return;
        // 没有海拔标志且值为 0 → 是"未设置"的默认值，不是真的 0m，丢弃
        if (!hasAlt && a == 0.0) return;
        double prev = altM;
        altM = Double.isNaN(prev) ? a : prev + (a - prev) * 0.25;
        altAt = System.currentTimeMillis();
    }

    /** 屏幕点亮 = 上车：注册动态广播（车机休眠唤醒不会重发 BOOT_COMPLETED） */
    private void registerScreenOnReceiver() {
        try {
            screenOnReceiver = new BroadcastReceiver() {
                @Override public void onReceive(Context c, Intent i) {
                    autoRestartTlIfEnabled();
                }
            };
            IntentFilter f = new IntentFilter(Intent.ACTION_SCREEN_ON);
            registerReceiver(screenOnReceiver, f);
        } catch (Throwable t) {
            Log.w("P7TL", "注册屏幕点亮广播失败: " + t);
        }
    }

    /** 满足开关 + 冷却条件时，后台重启红绿灯 App 恢复它的 SDK 日志 */
    private void autoRestartTlIfEnabled() {
        final Prefs p = Prefs.load(this);
        if (!p.tlAutoRestart || !p.tl) return;
        long now = System.currentTimeMillis();
        if (now - lastTlRestartAt < TL_RESTART_COOLDOWN_MS) return;
        lastTlRestartAt = now;
        new Thread(new Runnable() {
            @Override public void run() {
                String r = TlSource.restartApp(PushService.this);
                Log.i("P7TL", "上车自动重启: " + r.split("\n")[0]);
            }
        }).start();
    }

    /**
     * 仪表端版本自检：status.json 里的 version 与本机 versionName 不一致就推一次新二进制。
     *
     * 安全性：仪表端 daemon 对新二进制有「size/mtime 稳定 2 秒 + ELF 头校验」双闸
     * （见 upgrade.go），FTP 传半截或断流都不会被采纳，最多是这次升级失败、旧版本继续跑。
     * 首次部署（status.json 不存在）不在这里处理：那需要建目录、传脚本和字体，
     * 仍由「一键部署」完成。
     */
    private void checkClusterVersion() {
        new Thread(new Runnable() {
            @Override public void run() {
                try {
                    String my;
                    try {
                        my = getPackageManager().getPackageInfo(getPackageName(), 0).versionName;
                    } catch (Throwable t) {
                        return;
                    }
                    org.json.JSONObject st = deploy.status();
                    String at = st.optString("version", "");
                    if (at.isEmpty() || at.equals(my)) return;
                    // 只在驻车时替换：daemon 热升级会先清掉自己的像素再 exec，
                    // 行驶中做会让叠加层空白 1~2 秒。行驶中就等下次启动/下次驻车。
                    String mode = st.optString("mode", "");
                    if (!"park".equals(mode)) {
                        Log.i("P7Update", "仪表端 " + at + " 落后于 " + my + "，当前 " + mode + "，等驻车再更新");
                        return;
                    }
                    Log.i("P7Update", "仪表端 " + at + " → 本机 " + my + "，自动推送新二进制");
                    updateNotification("仪表端更新中 " + at + " → " + my + "…");
                    deploy.pushBinary(null);
                    updateNotification("仪表端已更新到 " + my);
                    Log.i("P7Update", "新二进制已上传，等待仪表端热替换");
                } catch (Throwable t) {
                    // 仪表没部署过 / FTP 不通 / 正在升级：都不影响数据桥，静默跳过
                    Log.w("P7Update", "版本自检跳过: " + t);
                }
            }
        }).start();
    }

    private long notifNextTry = 0;

    /**
     * 自查通知使用权，缺了就用本地 adb 自动补（车机没有可跳转的设置页）。
     * 一分钟最多查一次；adb 还没授权时这次会失败，授权成功后下一分钟自动补上。
     */
    private void maybeGrantNotif() {
        if (prefs == null || !(prefs.lyric || prefs.nav)) return;
        long now = System.currentTimeMillis();
        if (now < notifNextTry) return;
        // 15 秒重试一次：adb 刚授权完就能马上补上，不用等一分钟
        notifNextTry = now + 15 * 1000L;
        if (LocalAdb.notifGranted(this)) return;
        new Thread(new Runnable() {
            @Override public void run() {
                LocalAdb.grantNotificationListener(PushService.this);
            }
        }).start();
    }

    /** 歌词里可能有引号/反斜杠，直接拼 JSON 会坏，做个最小转义 */
    private static String esc(String v) {
        if (v == null) return "";
        StringBuilder b = new StringBuilder(v.length() + 8);
        for (int i = 0; i < v.length(); i++) {
            char c = v.charAt(i);
            switch (c) {
                case '"': b.append("\\\""); break;
                case '\\': b.append("\\\\"); break;
                case '\n': b.append("\\n"); break;
                case '\r': break;
                case '\t': b.append(' ');
                case '\u0001': break;
                default: b.append(c);
            }
        }
        return b.toString();
    }

    private void createChannel() {
        if (Build.VERSION.SDK_INT >= 26) {
            NotificationChannel ch = new NotificationChannel(CH_ID, "仪表数据桥",
                    NotificationManager.IMPORTANCE_LOW);
            ch.setShowBadge(false);
            NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
            if (nm != null) nm.createNotificationChannel(ch);
        }
    }

    private Notification buildNotification(String text) {
        Intent i = new Intent(this, MainActivity.class);
        PendingIntent pi = PendingIntent.getActivity(this, 0, i, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder b;
        if (Build.VERSION.SDK_INT >= 26) {
            b = new Notification.Builder(this, CH_ID);
        } else {
            b = new Notification.Builder(this);
        }
        return b.setContentTitle("P7 仪表助手 · 数据桥")
                .setContentText(text)
                .setSmallIcon(android.R.drawable.stat_sys_data_bluetooth)
                .setContentIntent(pi)
                .setOngoing(true)
                .build();
    }

    private void doPush() {
        doPush(false);
    }

    /** skipAdb=true 时跳过 CarProperty/导航的 adb 轮询，直接用缓存值（歌词换行时走这条，降低延迟） */
    private void doPush(final boolean skipAdb) {
        // 本次推送的序号，越新越大；真正写盘前用它判断是否已被更新的请求取代
        final int seq = pushSeq.incrementAndGet();
        prefs = Prefs.load(this);
        if (!prefs.bridge || !prefs.master) {
            // 数据桥关了就别占着仪表那条长连接：仪表没有客户端才会恢复写 status.json
            IcLink.stop();
            return;
        }
        final String host = prefs.host;
        if (!host.equalsIgnoreCase(deployHost)) {
            deploy.reset();
            deployHost = host;
        }
        // 长连接只在这里保活：目标没变时是空操作，变了会重连（见 IcLink.start）
        IcLink.start(host, prefs.linkPort);
        if (System.currentTimeMillis() - linkLogAt >= 30000) {
            linkLogAt = System.currentTimeMillis();
            Log.i("P7Link", "up=" + IcLink.isUp() + " statusAgeMs=" + IcLink.statusAgeMs()
                    + " err=" + IcLink.lastError());
        }
        final boolean wantVolt = prefs.volt;
        final boolean wantNav = prefs.nav;
        final boolean wantTpmsHi = prefs.tpmsHi;
        final boolean wantLyric = prefs.lyric;
        final boolean wantCabin = prefs.cabin;
        final boolean wantBsd = prefs.bsd;
        final boolean wantTl = prefs.tl;
        final boolean wantDynCar100 = prefs.dynRange && prefs.dynCar100;
        final int night = isNight() ? 1 : 0;

        // 取电压/导航都必须放后台：普通 uid 读 CarProperty 会被小鹏的 CarPermissionManager 拒掉，
        // 也读不到系统日志，只能走本地 adb 拿 shell（见 LocalAdb）；首次还要等用户在车机屏上
        // 点「允许 USB 调试」，可能几十秒，放主线程会 ANR。
        new Thread(new Runnable() {
            @Override public void run() {
                Float volt = null;
                float[] tp = null;
                Float cabin = null;
                Float odo = null, soc = null, range = null, outside = null;
                Integer bsdL = null, bsdR = null;
                // 底部 4 项如果选了总里程/电量/续航/车外温度，先向常驻代理要一次快照。
                if (bottomNeedsProbe(prefs.bottomItems)) CarProbe.poll(PushService.this);
                // skipAdb 时直接用缓存值（歌词换行快速推送）；否则走 adb 轮询。
                // 电压、导航、高精度胎压、车内温度 任一项开启才需要连本地 adb。
                if (skipAdb) {
                    if (wantVolt && lastGoodVolt != null
                            && System.currentTimeMillis() - lastVoltAt < 60000) {
                        volt = lastGoodVolt;
                    }
                    if (wantTpmsHi && lastGoodTpms != null
                            && System.currentTimeMillis() - lastTpmsAt < 60000) {
                        tp = lastGoodTpms;
                    }
                    if (wantCabin && lastGoodCabin != null
                            && System.currentTimeMillis() - lastCabinAt < 60000) {
                        cabin = lastGoodCabin;
                    }
                    if (wantBsd && lastGoodBsd != null
                            && System.currentTimeMillis() - lastBsdAt < 3000) {
                        bsdL = lastGoodBsd[0];
                        bsdR = lastGoodBsd[1];
                    }
                } else if (wantVolt || wantNav || wantTpmsHi || wantCabin) {
                    // BSD 不在这里：它由常驻探针 + 变化即推负责，不需要再连一次共享 adb
                    LocalAdb.Signals sig = LocalAdb.read(PushService.this, wantVolt || wantTpmsHi || wantCabin, wantNav);
                    // 四轮胎压：仅当用户选择「高精度胎压」时才推。默认走仪表总线（0.1 bar），
                    // 这样不依赖 adb、也不绕开原厂数据链，符合程序初衷。
                    if (sig != null && wantTpmsHi) {
                        boolean all = true;
                        for (int i = 0; i < 4; i++) {
                            if (Float.isNaN(sig.tpms[i]) || sig.tpms[i] < 0.5f || sig.tpms[i] > 5.0f) {
                                all = false;
                                break;
                            }
                        }
                        if (all) {
                            tp = sig.tpms.clone();
                            lastGoodTpms = tp;
                            lastTpmsAt = System.currentTimeMillis();
                        }
                    }
                    if (tp == null && wantTpmsHi && lastGoodTpms != null
                            && System.currentTimeMillis() - lastTpmsAt < 60000) {
                        tp = lastGoodTpms;
                    }
                    if (wantVolt && sig != null && !Float.isNaN(sig.volt) && sig.volt > 6 && sig.volt < 20) {
                        volt = sig.volt;
                        lastGoodVolt = sig.volt;
                        lastVoltAt = System.currentTimeMillis();
                    } else if (wantVolt && lastGoodVolt != null
                            && System.currentTimeMillis() - lastVoltAt < 60000) {
                        // 偶尔一次探测失败不要立刻把电压从画面上抹掉，60 秒内沿用上次的值
                        volt = lastGoodVolt;
                    }
                    // 车内温度：真实值（HVAC_INNER_TEMPERATURE），仪表总线上只有空调"设定"温度
                    if (wantCabin && sig != null && !Float.isNaN(sig.cabin) && sig.cabin > -30 && sig.cabin < 80) {
                        cabin = sig.cabin;
                        lastGoodCabin = sig.cabin;
                        lastCabinAt = System.currentTimeMillis();
                    } else if (wantCabin && lastGoodCabin != null
                            && System.currentTimeMillis() - lastCabinAt < 60000) {
                        cabin = lastGoodCabin;
                    }
                }
                // 盲区统一取常驻探针的实时缓存（100ms 采样，纯内存读取，不占 adb）。
                // 不再用 10 秒一次的 p7volt 探针旧值覆盖，避免圆弧回跳/滞后。
                // 盲区统一取常驻探针的实时缓存（纯内存读取，不占 adb）。
                // 注意这里必须带 !skipAdb：skipAdb 是「盲区变化立即推送」这条快路径，
                // 上方已经用 bsdTick 确认过的 lastGoodBsd 填好了；如果这里再读一次
                // readBsd()，读到的可能还是探针尚未刷新的旧值，会把刚确认的新值覆盖回去
                // —— 实测表现就是"圆弧灭了却迟迟不消失、还出现左右同时亮的假状态"。
                if (wantBsd && !skipAdb) {
                    int[] live = LocalAdb.readBsd();
                    if (live != null) {
                        bsdL = live[0];
                        bsdR = live[1];
                        lastGoodBsd = live;
                        lastBsdAt = System.currentTimeMillis();
                    } else if (lastGoodBsd != null
                            && System.currentTimeMillis() - lastBsdAt < 3000) {
                        bsdL = lastGoodBsd[0];
                        bsdR = lastGoodBsd[1];
                    }
                }
                if (CarProbe.fresh()) {
                    float v = CarProbe.odo();
                    if (!Float.isNaN(v) && v > 0) odo = v;
                    v = CarProbe.soc();
                    if (!Float.isNaN(v) && v >= 0 && v <= 100) soc = v;
                    v = CarProbe.rangeKm();
                    if (!Float.isNaN(v) && v > 0) range = v;
                    v = CarProbe.outside();
                    if (!Float.isNaN(v) && v > -60 && v < 100) outside = v;
                }
                final Float fvolt = volt;
                final Float fcabin = cabin;
                final Float fodo = odo, fsoc = soc, frange = range, foutside = outside;
                final Integer fbsdL = bsdL, fbsdR = bsdR;

                // 导航取数优先用日志通道（有真实剩余里程/时间），退回到通知栏解析
                final boolean navFresh;
                final double navDist, navTime;
                final String navArrive;
                if (!wantNav) {
                    navFresh = false;
                    navDist = navTime = -1;
                    navArrive = "";
                } else if (NavSource.fresh()) {
                    navFresh = true;
                    navDist = NavSource.distM;
                    navTime = NavSource.timeS;
                    navArrive = NavSource.arrive;
                } else if (NavWatcher.hasFresh()) {
                    navFresh = true;
                    navDist = NavWatcher.latest.distM;
                    navTime = NavWatcher.latest.timeS;
                    navArrive = NavWatcher.latest.arrive;
                } else {
                    navFresh = false;
                    navDist = navTime = -1;
                    navArrive = "";
                }

                StringBuilder js = new StringBuilder();
                js.append("{\"ts\":").append(System.currentTimeMillis());
                if (tp != null) {
                    js.append(",\"tpms\":[");
                    for (int i = 0; i < 4; i++) {
                        if (i > 0) js.append(',');
                        js.append(String.format(java.util.Locale.ROOT, "%.4f", tp[i]));
                    }
                    js.append(']');
                }
                if (fvolt != null) {
                    js.append(",\"volt\":").append(String.format(java.util.Locale.ROOT, "%.2f", fvolt));
                }
                if (fcabin != null) {
                    js.append(",\"cabin\":").append(String.format(java.util.Locale.ROOT, "%.1f", fcabin));
                }
                if (fodo != null) {
                    js.append(",\"odo\":").append(String.format(java.util.Locale.ROOT, "%.1f", fodo));
                }
                if (fsoc != null) {
                    js.append(",\"soc\":").append(String.format(java.util.Locale.ROOT, "%.0f", fsoc));
                }
                if (frange != null) {
                    js.append(",\"range\":").append(String.format(java.util.Locale.ROOT, "%.0f", frange));
                }
                if (foutside != null) {
                    js.append(",\"outside\":").append(String.format(java.util.Locale.ROOT, "%.0f", foutside));
                }
                if (fbsdL != null) {
                    js.append(",\"bsd\":[").append(fbsdL).append(',').append(fbsdR).append(']');
                }
                // 动态续航可选数据源：车机近百公里平均能耗（PowerCenter，kWh/100km）。
                // fresh 过期（60s）就不带这个字段，仪表自动退回本地平均能耗。
                if (wantDynCar100 && DynEnergy.fresh()) {
                    js.append(",\"avg100\":").append(String.format(java.util.Locale.ROOT,
                            "%.3f", DynEnergy.value()));
                }
                js.append(",\"night\":").append(night);
                // 预约充电（车机 CarProperty 解析结果）：仪表用它判"定时充电"并显示开始时间
                if (CarProbe.apptSet && CarProbe.apptH >= 0 && CarProbe.apptM >= 0) {
                    // on = TBOX_APPOINT_CHG_SET[0] != 0；raw 原样带出，方便标定各位含义
                    js.append(",\"appt\":{\"on\":").append(CarProbe.apptOn)
                      .append(",\"h\":").append(CarProbe.apptH)
                      .append(",\"m\":").append(CarProbe.apptM)
                      .append(",\"raw\":").append(CarProbe.apptRaw == null ? "null" : CarProbe.apptRaw.toString())
                      .append("}");
                }
                if (!Double.isNaN(altM) && System.currentTimeMillis() - altAt < 30000) {
                    js.append(",\"altM\":").append(
                            String.format(java.util.Locale.ROOT, "%.1f", altM));
                    if (satN >= 0) js.append(",\"satN\":").append(satN);
                }
                if (wantLyric && LyricSource.fresh()) {
                    js.append(",\"lyric\":{\"cur\":\"").append(esc(LyricSource.cur))
                      .append("\",\"next\":\"").append(esc(LyricSource.next))
                      .append("\",\"title\":\"").append(esc(LyricSource.title))
                      .append("\",\"artist\":\"").append(esc(LyricSource.artist))
                      .append("\",\"pos\":").append(String.format(java.util.Locale.ROOT, "%.3f",
                              LyricSource.progress < 0 ? 0 : LyricSource.progress))
                      .append(",\"play\":").append(LyricSource.playing ? 1 : 0)
                      .append("}");
                }
                if (navFresh) {
                    js.append(",\"nav\":{\"distM\":").append(Math.round(navDist))
                      .append(",\"timeS\":").append(Math.round(navTime))
                      .append(",\"arrive\":\"").append(navArrive == null ? "" : navArrive).append("\"}");
                }
                // 红绿灯：秒数在拼接时按"此刻"重算，所以复用缓存 payload 也不会停在旧数字上
                if (wantTl) {
                    js.append(',').append(TlSource.json());
                }
                js.append("}");

                String payload = js.toString();
                // 内容没变就不再重复推：文件通道 60 秒一次（别每 5 秒磨一次 eMMC）；
                // 长连接在线时降到 10 秒保底——仪表按"收到时刻 + ttlMs"判时效，
                // 超过 TTL 就会把电压/歌词/盲区当作失效清掉，不能等 60 秒。
                String core = payload.replaceAll("\"ts\":\\d+,?", "");
                long now = System.currentTimeMillis();
                synchronized (PushService.this) {
                    if (core.equals(lastCore) && now - lastPush < (IcLink.isUp() ? 9000 : 60000)) {
                        return;
                    }
                }
                // 已有更新的推送在途 → 本次丢弃，避免旧 payload 覆盖新 payload
                if (seq != pushSeq.get()) {
                    return;
                }
                pushLock.acquireUninterruptibly();
                try {
                    // 等锁期间可能又来了更新的推送，再判一次
                    if (seq != pushSeq.get()) {
                        return;
                    }
                    deploy.pushExt(payload);
                    lastPush = System.currentTimeMillis();
                    synchronized (PushService.this) {
                        lastCore = core; // 成功落盘后才记为已推，失败可以重试
                    }
                    String info = (fvolt != null
                            ? String.format(java.util.Locale.ROOT, "电压 %.1fV", fvolt)
                            : "电压 — (" + LocalAdb.state() + ")")
                            + " · " + (navFresh ? "导航 " + Math.round(navDist / 1000) + "km/" + Math.round(navTime / 60) + "min" : "导航 —")
                            + (wantTl ? " · 红绿灯 " + TlSource.describe() : "");
                    lastInfo = info;
                    updateNotification(info);
                } catch (Throwable t) {
                    lastInfo = "推送失败：" + t.getMessage();
                    updateNotification(lastInfo);
                    deploy.reset();
                } finally {
                    pushLock.release();
                }
            }
        }).start();
    }

    private static boolean bottomNeedsProbe(String[] items) {
        if (items == null) return false;
        for (String it : items) {
            if ("odo".equals(it) || "soc".equals(it) || "range".equals(it) || "outside".equals(it)) return true;
        }
        return false;
    }

    private String deployHost = "";
    private String lastCore = "";
    /** 长连接诊断日志限频（30 秒一条，和遥测/推送频率无关） */
    private long linkLogAt;

    /**
     * 推送序号：每次 doPush 自增。写 ext.json 前比对，不是最新就丢弃。
     *
     * 为什么需要：doPush 每次 new Thread，歌词(400ms)、盲区(变化即推)、主循环(10s) 会同时
     * 产生多个线程，各自持有一份 payload。FTP 写入快慢不一，**后完成的旧 payload 会覆盖
     * 先完成的新 payload**，表现为右侧盲区"亮了很久才显示、灭了很久才消失"。
     */
    private static final java.util.concurrent.atomic.AtomicInteger pushSeq =
            new java.util.concurrent.atomic.AtomicInteger(0);

    /** 推送串行锁：ext.json 必须单写者，配合 pushSeq 保证落盘的一定是最新数据 */
    private static final java.util.concurrent.Semaphore pushLock =
            new java.util.concurrent.Semaphore(1, true);

    /** 判断当前是否夜间：与车机 App 主题共用 NightMode 的同一套逻辑 */
    private boolean isNight() {
        return NightMode.effectiveNight(this);
    }

    private void updateNotification(String text) {
        try {
            NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
            if (nm != null) nm.notify(1, buildNotification(text));
        } catch (Throwable ignored) {
        }
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        return START_STICKY;
    }

    @Override
    public void onDestroy() {
        running = false;
        if (inst == this) inst = null;
        if (lm != null && locListener != null) {
            try { lm.removeUpdates(locListener); } catch (Throwable ignored) { }
            locListener = null;
        }
        if (screenOnReceiver != null) {
            try { unregisterReceiver(screenOnReceiver); } catch (Throwable ignored) { }
            screenOnReceiver = null;
        }
        IcLink.stop();
        if (handler != null && tick != null) handler.removeCallbacks(tick);
        if (handler != null) handler.removeCallbacks(tlTick);
        if (handler != null) handler.removeCallbacks(navTick);
        if (deploy != null) deploy.reset();
        super.onDestroy();
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    public static void start(Context c) {
        try {
            Intent i = new Intent(c, PushService.class);
            if (Build.VERSION.SDK_INT >= 26) {
                c.startForegroundService(i);
            } else {
                c.startService(i);
            }
        } catch (Throwable ignored) {
        }
    }

    public static void stop(Context c) {
        try {
            c.stopService(new Intent(c, PushService.class));
        } catch (Throwable ignored) {
        }
    }
}
