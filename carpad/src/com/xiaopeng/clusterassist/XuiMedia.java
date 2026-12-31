package com.xiaopeng.clusterassist;

import android.content.Context;
import android.os.IBinder;
import android.os.Parcel;
import android.os.SystemClock;
import android.util.Log;

import java.lang.reflect.Method;

/**
 * 歌词主通道：直接向车机自带的 XuiService 要（IMediaCenter binder）。
 *
 * 链路（2027-01-01 实车 E28U 实测）：
 *   ServiceManager.getService("XuiServiceManager")        // 系统服务，普通 APK 可调
 *   → transact(1) 写入 token com.xiaopeng.xuimanager.IXUIService + "mediacenter"
 *   → readStrongBinder() 得到 IMediaCenter（binder 复用，断了才重连）
 *   → transact(19) 当前媒体信息：has(int) → mediaId、歌名、专辑、歌手
 *   → transact(53) 当前歌词：has(int) → mediaId、歌名、歌手、占位、type、LRC 原文
 *   → transact(20) 播放进度：n(int) + n 个 long，实测 [当前秒, 总时长秒]
 *   → transact(18) 播放状态：一个 int（实测播放中为 0）
 *
 * 进度只有整秒，所以对外 positionMs() 用「基准 + min(已过时间, 950ms)」外推补平滑。
 * 独立守护线程 xui-media 每 400ms 采一次；四个调用全都拿不到 → 认定 binder 已死，下一拍重连。
 * 15 秒内拿到过数据才算通道活着（ok()），切歌短暂空窗不会被误判掉线。
 */
public final class XuiMedia {

    private static final String TAG = "P7XuiMedia";

    private static final String SVC = "XuiServiceManager";
    private static final String TOKEN_XUI = "com.xiaopeng.xuimanager.IXUIService";
    private static final String TOKEN_MC = "com.xiaopeng.xuimanager.mediacenter.IMediaCenter";
    private static final String PART = "mediacenter";

    private static final int T_STATUS = 18;
    private static final int T_INFO = 19;
    private static final int T_POS = 20;
    private static final int T_LYRIC = 53;

    private static final long POLL_MS = 400;
    private static final long FRESH_MS = 15000;
    private static final long POS_EXTRAP_MS = 950;

    private static volatile boolean started;
    private static volatile IBinder mc;

    // 对外快照（全部 volatile，读方无需加锁）
    private static volatile boolean hasMedia;
    private static volatile String title = "";
    private static volatile String artist = "";
    private static volatile String lrc = "";
    private static volatile String lrcType = "";
    private static volatile long durationMs = -1;
    private static volatile boolean playing;
    private static volatile int status = -1;
    private static volatile long lastOkAt;
    private static volatile String lastErr = "";

    // 进度平滑：整秒值一变就换基准
    private static volatile long basePosMs;
    private static volatile long baseAt;

    private static long lastLogAt;

    private XuiMedia() {
    }

    /** 懒启动守护线程；重复调用安全 */
    public static synchronized void start(Context ctx) {
        if (started) return;
        started = true;
        Thread th = new Thread(new Runnable() {
            @Override public void run() {
                while (true) {
                    try {
                        tick();
                    } catch (Throwable t) {
                        lastErr = String.valueOf(t);
                    }
                    try {
                        Thread.sleep(POLL_MS);
                    } catch (InterruptedException e) {
                        return;
                    }
                }
            }
        }, "xui-media");
        th.setDaemon(true);
        th.start();
        Log.i(TAG, "xui-media 线程已启动");
    }

    /** 强制重连（设置页/诊断用） */
    public static synchronized void restart() {
        mc = null;
        lastOkAt = 0;
        lastErr = "";
        Log.i(TAG, "强制重连");
    }

    /** 通道活着：15 秒内拿到过数据 */
    public static boolean ok() {
        long a = lastOkAt;
        return a > 0 && System.currentTimeMillis() - a < FRESH_MS;
    }

    /** 有可用的音乐信息（有歌名或歌词原文） */
    public static boolean hasContent() {
        return !title.isEmpty() || !lrc.isEmpty();
    }

    public static boolean hasMedia() { return hasMedia; }
    public static String title() { return title; }
    public static String artist() { return artist; }
    public static String lrc() { return lrc; }
    public static String lrcType() { return lrcType; }
    public static long durationMs() { return durationMs; }
    public static boolean playing() { return playing; }
    public static int status() { return status; }
    public static String lastError() { return lastErr; }

    /** 平滑后的播放位置（毫秒） */
    public static long positionMs() {
        long p = basePosMs;
        long t = baseAt;
        if (p <= 0 || t <= 0) return 0;
        long d = SystemClock.elapsedRealtime() - t;
        if (d < 0) d = 0;
        if (d > POS_EXTRAP_MS) d = POS_EXTRAP_MS;
        return p + d;
    }

    /** 一行诊断文本（日志/排障用） */
    public static String diag() {
        return "ok=" + ok() + " media=" + hasMedia + " title=" + title + " artist=" + artist
                + " type=" + lrcType + " lrcLen=" + lrc.length()
                + " posMs=" + positionMs() + " durMs=" + durationMs
                + " state=" + status + " err=" + lastErr;
    }

    // ---------------- 采集 ----------------

    private static void tick() {
        long now = System.currentTimeMillis();
        if (mc == null) {
            mc = connect();
            if (mc == null) {
                logThrottled(now, "连接 XuiService 失败: " + lastErr);
                return;
            }
            Log.i(TAG, "IMediaCenter 已连接");
        }

        Info info = fetchInfo();
        Lyr lyr = fetchLyric();
        long[] pos = fetchPos();
        int st = fetchStatus();

        if (info == null && lyr == null && pos == null && st < 0) {
            // 四个调用全都拿不到 → binder 已死，下一拍重连
            mc = null;
            logThrottled(now, "四个调用全空，binder 置空待重连");
            return;
        }

        if (info != null) {
            hasMedia = info.has;
            if (info.has) {
                title = cleanText(info.title);
                artist = cleanText(info.artist);
            } else {
                title = "";
                artist = "";
            }
        }
        if (lyr != null) {
            if (lyr.has) {
                lrcType = cleanText(lyr.type);
                String txt = cleanLrc(lyr.text);
                // 只认 type == "lrc"（逐字词 krc/qrc 等丢弃）；空歌词丢弃
                lrc = ("lrc".equals(lrcType) && txt != null && !txt.isEmpty()) ? txt : "";
            } else {
                lrcType = "";
                lrc = "";
            }
        }
        if (pos != null) {
            long curSec = pos[0];
            long durSec = pos.length > 1 ? pos[1] : -1;
            if (durSec > 0) durationMs = durSec * 1000L;
            if (curSec >= 0) {
                long ms = curSec * 1000L;
                if (ms != basePosMs) {
                    basePosMs = ms;
                    baseAt = SystemClock.elapsedRealtime();
                }
            }
        }
        if (st >= 0) {
            status = st;
            playing = (st == 0);
        }
        lastOkAt = now;
        logThrottled(now, diag());
    }

    private static void logThrottled(long now, String msg) {
        if (now - lastLogAt < 5000) return;
        lastLogAt = now;
        Log.i(TAG, msg);
    }

    private static IBinder connect() {
        try {
            Class<?> sm = Class.forName("android.os.ServiceManager");
            Method gs = sm.getMethod("getService", String.class);
            IBinder b = (IBinder) gs.invoke(null, SVC);
            if (b == null) {
                lastErr = "XuiServiceManager 不存在";
                return null;
            }
            Parcel d = Parcel.obtain();
            Parcel r = Parcel.obtain();
            try {
                d.writeInterfaceToken(TOKEN_XUI);
                d.writeString(PART);
                if (!b.transact(1, d, r, 0)) {
                    lastErr = "transact(1) 失败";
                    return null;
                }
                r.setDataPosition(0);
                r.readException();
                IBinder out = r.readStrongBinder();
                if (out == null) lastErr = "readStrongBinder=null";
                return out;
            } finally {
                d.recycle();
                r.recycle();
            }
        } catch (Throwable t) {
            lastErr = "connect: " + t;
            return null;
        }
    }

    /** 发一个 IMediaCenter 调用；失败返回 null。返回的 Parcel 已跳过异常头，调用方负责 recycle。 */
    private static Parcel call(int code) {
        IBinder b = mc;
        if (b == null) return null;
        Parcel d = Parcel.obtain();
        Parcel r = Parcel.obtain();
        try {
            d.writeInterfaceToken(TOKEN_MC);
            if (!b.transact(code, d, r, 0)) {
                r.recycle();
                lastErr = "transact(" + code + ") 返回 false";
                return null;
            }
            r.setDataPosition(0);
            r.readException();
            return r;
        } catch (Throwable t) {
            lastErr = "call(" + code + "): " + t;
            r.recycle();
            return null;
        } finally {
            d.recycle();
        }
    }

    private static final class Info {
        final boolean has;
        final String id, title, artist;
        Info(boolean has, String id, String title, String artist) {
            this.has = has; this.id = id; this.title = title; this.artist = artist;
        }
    }

    private static final class Lyr {
        final boolean has;
        final String type, text;
        Lyr(boolean has, String type, String text) {
            this.has = has; this.type = type; this.text = text;
        }
    }

    private static Info fetchInfo() {
        Parcel r = call(T_INFO);
        if (r == null) return null;
        try {
            int has = r.readInt();
            if (has == 0) return new Info(false, "", "", "");
            String id = str(r);
            String t = str(r);
            String album = str(r);
            String a = str(r);
            return new Info(true, id, t == null ? "" : t, a == null ? "" : a);
        } catch (Throwable t) {
            lastErr = "fetchInfo: " + t;
            return null;
        } finally {
            r.recycle();
        }
    }

    private static Lyr fetchLyric() {
        Parcel r = call(T_LYRIC);
        if (r == null) return null;
        try {
            int has = r.readInt();
            if (has == 0) return new Lyr(false, "", "");
            String id = str(r);      // mediaId
            String t = str(r);       // 歌名
            String a = str(r);       // 歌手
            String f3 = str(r);      // 占位（实测为空串）
            String type = str(r);    // lrc / krc / qrc …
            String text = str(r);    // 歌词原文
            return new Lyr(true, type == null ? "" : type, text == null ? "" : text);
        } catch (Throwable t) {
            lastErr = "fetchLyric: " + t;
            return null;
        } finally {
            r.recycle();
        }
    }

    private static long[] fetchPos() {
        Parcel r = call(T_POS);
        if (r == null) return null;
        try {
            int n = r.readInt();
            if (n <= 0) return null;
            if (n > 8) n = 8;
            long[] out = new long[n];
            for (int i = 0; i < n; i++) out[i] = r.readLong();
            return out;
        } catch (Throwable t) {
            lastErr = "fetchPos: " + t;
            return null;
        } finally {
            r.recycle();
        }
    }

    private static int fetchStatus() {
        Parcel r = call(T_STATUS);
        if (r == null) return -1;
        try {
            return r.readInt();
        } catch (Throwable t) {
            lastErr = "fetchStatus: " + t;
            return -1;
        } finally {
            r.recycle();
        }
    }

    private static String str(Parcel r) {
        try {
            return r.readString();
        } catch (Throwable t) {
            lastErr = "readString: " + t;
            return null;
        }
    }

    /** 歌名/歌手等短文本清洗：含控制字符或替换符判为读错位，整条作废 */
    private static String cleanText(String s) {
        if (s == null) return "";
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '\uFFFD' || (c < 0x20 && c != '\t')) return "";
        }
        return s.trim();
    }

    /** LRC 清洗：允许换行/回车/制表，其余控制字符或替换符整条作废 */
    private static String cleanLrc(String s) {
        if (s == null) return null;
        if (s.length() > 200000) return null;
        for (int i = 0; i < s.length(); i++) {
            char c = s.charAt(i);
            if (c == '\uFFFD') return null;
            if (c < 0x20 && c != '\n' && c != '\r' && c != '\t') return null;
        }
        return s;
    }
}
