package com.xiaopeng.clusterassist;

import android.content.Context;
import android.util.Base64;
import android.util.Log;

import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.charset.Charset;
import java.security.KeyPair;
import java.security.interfaces.RSAPublicKey;

/**
 * 车机常驻车辆数据代理（{@code tools/carprobe} 的 {@code cp.Agent}）的 App 侧客户端与生命周期。
 *
 * <p>为什么要有它：电压/车内温度/高精度胎压原来走一次性 {@code p7volt.Probe}，
 * 每个样本要 fork 一个 ART 运行时（实测 0.95 s 墙钟、0.14 s CPU），所以只能 10 秒取一次。
 * 常驻代理以 shell UID 起一次、1 Hz 轮询 CarProperty，App 侧一次环回快照约 10 ms
 * （26 项属性实测 0.2% 单核）。</p>
 *
 * <p>协议（见 {@code tools/carprobe}）：连 127.0.0.1:17666，发一行 {@code snapshot}，
 * 读回一行 JSON；每项是 {@code {"v":值,"st":状态,...}}，{@code st==0} 才可用。</p>
 *
 * <p>可控失败：代理没起来、没授权、快照超时都只返回 false，调用方回落到原来的一次性探针，
 * 不改变任何既有行为。生命周期只在第一次 {@link #poll} 时拉起，失败按 15 秒退避重试。</p>
 */
public final class CarProbe {
    private static final String TAG = "P7CarProbe";
    private static final Charset UTF8 = Charset.forName("UTF-8");
    private static final String HOST = "127.0.0.1";
    private static final int PORT = 17666;
    /** 独立目录，不与开发侧 deploy.py 的 /data/local/tmp/p7-carprobe 互相覆盖 */
    private static final String DIR = "/data/local/tmp/p7-carprobe-app";
    private static final String JAR = DIR + "/agent.jar";
    private static final String PID = DIR + "/agent.pid";
    private static final String ASSET = "p7carprobe.jar";
    private static final int ASSET_MAX = 256 * 1024;
    /** 快照 ~4KB；tl 最多 32KB 文本（JSON 转义后接近翻倍），留足余量 */
    private static final int LINE_MAX = 192 * 1024;
    /** 快照超过这个年龄就当不可用（代理 1 秒一采） */
    private static final long FRESH_MS = 5000;
    /** 拉起失败后的退避：别让每个慢循环都去连一次 adb */
    private static final long ENSURE_RETRY_MS = 15000;

    private static final Object LOCK = new Object();
    private static volatile float volt = Float.NaN;
    private static volatile float cabin = Float.NaN;
    private static volatile float tpmsFl = Float.NaN, tpmsFr = Float.NaN, tpmsRl = Float.NaN, tpmsRr = Float.NaN;
    private static volatile float odo = Float.NaN, soc = Float.NaN, rangeKm = Float.NaN, outside = Float.NaN;
    /** 预约充电：车机 TBOX_APPOINT_CHG_SET 解析结果（仪表 DBus 那两项读不到） */
    static volatile boolean apptSet = false, apptOn = false;
    static volatile int apptH = -1, apptM = -1;
    static volatile org.json.JSONArray apptRaw = null; // 原始 [2,22,0,31,63]，诊断用
    private static volatile long at;
    private static long nextEnsure;
    private static long lastLogAt;
    private static boolean logged;
    private static String lastError = "未启动";
    /** 代理进程挂在这条长命 shell 流上：流在进程就在，流断进程就没了（与 p7bsd 同一套路） */
    private static AdbClient streamClient;
    private static AdbClient.ShellStream stream;

    private CarProbe() {
    }

    /** 是否有 5 秒内的常驻快照 */
    public static boolean fresh() {
        long t = at;
        return t > 0 && System.currentTimeMillis() - t < FRESH_MS;
    }

    public static float volt() {
        return volt;
    }

    public static float cabin() {
        return cabin;
    }

    /** 四轮胎压（bar，FL FR RL RR），无效为 NaN */
    public static float[] tpms() {
        return new float[]{tpmsFl, tpmsFr, tpmsRl, tpmsRr};
    }

    /** 总里程 km，无效 NaN */
    public static float odo() { return odo; }
    /** 电量 %，无效 NaN */
    public static float soc() { return soc; }
    /** 续航 km（WLTP 优先，缺失用 CLTC），无效 NaN */
    public static float rangeKm() { return rangeKm; }
    /** 车外温度 ℃，无效 NaN */
    public static float outside() { return outside; }

    public static String describe() {
        return fresh() ? ("代理 " + (System.currentTimeMillis() - at) + "ms") : ("代理不可用: " + lastError);
    }

    /**
     * 向代理要一段文本日志：{@code "tl"}（红绿灯日志文件尾部）或 {@code "nav"}（导航 logcat 尾部）。
     *
     * <p>返回 null 表示代理不可用（没起来/命令失败），调用方回落到原来的 adb 读取。</p>
     */
    public static String logText(String cmd) {
        Socket s = new Socket();
        try {
            s.connect(new InetSocketAddress(HOST, PORT), 300);
            s.setSoTimeout(2000);
            OutputStream o = s.getOutputStream();
            o.write((cmd + "\n").getBytes(UTF8));
            o.flush();
            String line = readLine(new BufferedInputStream(s.getInputStream()));
            if (line == null) return null;
            JSONObject obj = new JSONObject(line);
            if (!obj.optBoolean("ok", false)) return null;
            return obj.optString("text", null);
        } catch (Throwable t) {
            lastError = t.getClass().getSimpleName() + (t.getMessage() == null ? "" : ": " + t.getMessage());
            return null;
        } finally {
            try {
                s.close();
            } catch (Throwable ignored) {
            }
        }
    }

    /**
     * 取一次快照；没有就尝试拉起代理。
     *
     * <p>必须在后台线程调用（会连 adb 拉起进程）。成功返回 true，调用方应优先使用
     * {@link #volt()}/{@link #cabin()}/{@link #tpms()}。</p>
     */
    public static boolean poll(Context ctx) {
        long t0 = System.currentTimeMillis();
        if (readOnce()) {
            logOnce(t0);
            return true;
        }
        ensure(ctx);
        if (readOnce()) {
            logOnce(t0);
            return true;
        }
        return false;
    }

    // ---------- 读快照 ----------

    private static boolean readOnce() {
        Socket s = new Socket();
        try {
            s.connect(new InetSocketAddress(HOST, PORT), 500);
            s.setSoTimeout(1200);
            OutputStream o = s.getOutputStream();
            o.write("snapshot\n".getBytes(UTF8));
            o.flush();
            String line = readLine(new BufferedInputStream(s.getInputStream()));
            if (line == null || line.length() < 2) {
                lastError = "快照为空";
                return false;
            }
            return apply(new JSONObject(line));
        } catch (Throwable t) {
            lastError = t.getClass().getSimpleName() + (t.getMessage() == null ? "" : ": " + t.getMessage());
            return false;
        } finally {
            try {
                s.close();
            } catch (Throwable ignored) {
            }
        }
    }

    private static String readLine(InputStream in) throws Exception {
        ByteArrayOutputStream b = new ByteArrayOutputStream(4096);
        int c;
        while ((c = in.read()) != -1) {
            if (c == '\n') break;
            if (b.size() >= LINE_MAX) throw new Exception("快照行超过上限");
            b.write(c);
        }
        return b.size() == 0 ? null : new String(b.toByteArray(), UTF8);
    }

    private static boolean apply(JSONObject snap) {
        JSONObject props = snap.optJSONObject("props");
        if (props == null) {
            lastError = "快照没有 props";
            return false;
        }
        float v = number(props, "volt");
        float c = number(props, "cabin_temp");
        float fl = bar(number(props, "tpms_fl"));
        float fr = bar(number(props, "tpms_fr"));
        float rl = bar(number(props, "tpms_rl"));
        float rr = bar(number(props, "tpms_rr"));
        float od = number(props, "odo");
        float sc = number(props, "soc");
        float rg = number(props, "range_wltp");
        if (Float.isNaN(rg)) rg = number(props, "range_cltc");
        float ot = number(props, "outside_temp");
        // 预约充电设置：车机 CarProperty TBOX_APPOINT_CHG_SET(0x21411023)
        // 实测 [2, 22, 0, 31, 63] → [0]=开关(2=已设置)、[1]=时、[2]=分。
        // 仪表 DBus 的 get_host_tbox_appoint_chg_set_hour/min 在本车读不到，所以走车机侧。
        org.json.JSONArray ap = array(props, "appt_set");
        if (ap != null && ap.length() >= 3) {
            apptSet = true;
            apptOn = ap.optInt(0) != 0;
            apptH = ap.optInt(1);
            apptM = ap.optInt(2);
            apptRaw = ap;
        }
        if (!Float.isNaN(v)) volt = v;
        if (!Float.isNaN(c)) cabin = c;
        if (!Float.isNaN(od) && od > 0) odo = od;
        if (!Float.isNaN(sc) && sc >= 0 && sc <= 100) soc = sc;
        if (!Float.isNaN(rg) && rg > 0) rangeKm = rg;
        if (!Float.isNaN(ot) && ot > -60 && ot < 100) outside = ot;
        if (!Float.isNaN(fl)) tpmsFl = fl;
        if (!Float.isNaN(fr)) tpmsFr = fr;
        if (!Float.isNaN(rl)) tpmsRl = rl;
        if (!Float.isNaN(rr)) tpmsRr = rr;
        at = System.currentTimeMillis();
        lastError = "";
        return true;
    }

    /** 取一项属性的值；状态不是 0（不可用）返回 NaN */
    private static float number(JSONObject props, String key) {
        JSONObject o = props.optJSONObject(key);
        if (o == null || o.optInt("st", -1) != 0) return Float.NaN;
        double d = o.optDouble("v", Double.NaN);
        if (Double.isNaN(d) || Double.isInfinite(d)) return Float.NaN;
        return (float) d;
    }

    /**
     * 取一项数组属性。
     *
     * 不检查 st：本车 TBOX_APPOINT_CHG_SET 的 CarPropertyValue.status 恒为 15
     * （不是标准 STATUS_AVAILABLE=0），按 0 过滤会把预约设置整个丢掉——
     * 表现就是 ext 里永远没有 appt，仪表只能一直按"准备中/充电中"处理。
     * 只要 v 是数组就采信。
     */
    private static org.json.JSONArray array(JSONObject props, String key) {
        JSONObject o = props.optJSONObject(key);
        if (o == null) return null;
        return o.optJSONArray("v");
    }

    /** 探针给的是 kPa，仪表/状态里用 bar；超出合理区间视为无效 */
    private static float bar(float kpa) {
        if (Float.isNaN(kpa)) return Float.NaN;
        float b = kpa / 100f;
        return (b > 0.5f && b < 5.0f) ? b : Float.NaN;
    }

    // ---------- 生命周期 ----------

    private static void ensure(Context ctx) {
        synchronized (LOCK) {
            long now = System.currentTimeMillis();
            if (now < nextEnsure) return;
            nextEnsure = now + ENSURE_RETRY_MS;
        }
        try {
            byte[] jar = asset(ctx);
            if (jar == null || jar.length < 1024) {
                fail("资产 " + ASSET + " 缺失或过小");
                return;
            }
            if (!jarMatches(ctx, jar.length)) {
                push(ctx, jar);
            }
            openStream(ctx);
            for (int i = 0; i < 10; i++) {
                try {
                    Thread.sleep(300);
                } catch (InterruptedException ignored) {
                }
                if (readOnce()) {
                    Log.i(TAG, "常驻代理就绪，快照 " + jar.length + " B");
                    return;
                }
            }
            fail("拉起后 3 秒内没有快照");
        } catch (Throwable t) {
            fail(t.getClass().getSimpleName() + ": " + t.getMessage());
        }
    }

    private static byte[] asset(Context ctx) {
        InputStream in = null;
        try {
            in = ctx.getAssets().open(ASSET);
            ByteArrayOutputStream b = new ByteArrayOutputStream(32 * 1024);
            byte[] buf = new byte[8192];
            int n, total = 0;
            while ((n = in.read(buf)) > 0) {
                total += n;
                if (total > ASSET_MAX) throw new Exception("资产超过上限");
                b.write(buf, 0, n);
            }
            return b.toByteArray();
        } catch (Throwable t) {
            fail("读取资产失败: " + t.getMessage());
            return null;
        } finally {
            try {
                if (in != null) in.close();
            } catch (Throwable ignored) {
            }
        }
    }

    private static boolean jarMatches(Context ctx, int size) {
        try {
            String out = LocalAdb.shell(ctx, "wc -c < " + JAR + " 2>/dev/null", 8000);
            return out != null && out.trim().equals(String.valueOf(size));
        } catch (Throwable t) {
            return false;
        }
    }

    private static void push(Context ctx, byte[] jar) throws Exception {
        LocalAdb.shell(ctx, "mkdir -p " + DIR + " && rm -f " + JAR + " && : > " + JAR, 10000);
        String b64 = Base64.encodeToString(jar, Base64.NO_WRAP);
        final int chunk = 4096;
        for (int i = 0; i < b64.length(); i += chunk) {
            String part = b64.substring(i, Math.min(i + chunk, b64.length()));
            LocalAdb.shell(ctx, "printf %s '" + part + "' | base64 -d >> " + JAR, 15000);
        }
        String size = LocalAdb.shell(ctx, "wc -c < " + JAR, 8000);
        if (size == null || !size.trim().equals(String.valueOf(jar.length))) {
            throw new Exception("代理 jar 上传校验失败: " + size);
        }
    }

    /**
     * 用一条独立 adb 连接把代理开成前台命令，并持有这条 shell 流。
     *
     * <p>不能用一次性 {@code shell()} 起后台进程：那条 shell 一关闭，adbd 会把子进程带走，
     * 代理还没初始化完就没了（2026-12-01 实车踩到，日志 0 字节）。p7bsd 探针用的是同样的
     * 「长命流」，这里照抄。流一断（adbd 重启/连接抖动）就整条重建，进程也一起重来。</p>
     */
    private static void openStream(Context ctx) throws Exception {
        closeStream();
        if (LocalAdb.ensure(ctx) == null) {
            throw new Exception("本地 adb 未就绪: " + LocalAdb.state());
        }
        KeyPair kp = LocalAdb.keyPair(ctx);
        if (kp == null || !(kp.getPublic() instanceof RSAPublicKey)) {
            throw new Exception("本地 adb 密钥不可用");
        }
        AdbClient adb = new AdbClient(kp.getPrivate(), (RSAPublicKey) kp.getPublic(), "p7assist@xpeng");
        adb.connect(LocalAdb.HOST, LocalAdb.port(), 30000);
        // 代理用 createFile 写 pid 文件：上一次进程被 kill/车机重启后残留的 agent.pid
        // 会让它直接抛 FileAlreadyExistsException 起不来，先清掉。
        adb.shell("rm -f " + PID, 8000);
        String cmd = "ANDROID_ART_ROOT=/apex/com.android.art"
                + " ANDROID_I18N_ROOT=/apex/com.android.i18n"
                + " ANDROID_TZDATA_ROOT=/apex/com.android.tzdata"
                + " CLASSPATH=/system/framework/android.car.jar:" + JAR
                + " /system/bin/app_process /system/bin --nice-name=p7-carprobe-agent"
                + " cp.Agent --port " + PORT + " --period 1000 --pid " + PID;
        AdbClient.ShellStream s = adb.openShell(cmd);
        synchronized (LOCK) {
            streamClient = adb;
            stream = s;
        }
    }

    private static void closeStream() {
        AdbClient.ShellStream s;
        AdbClient c;
        synchronized (LOCK) {
            s = stream;
            c = streamClient;
            stream = null;
            streamClient = null;
        }
        if (s != null) {
            try {
                s.close();
            } catch (Throwable ignored) {
            }
        }
        if (c != null) {
            try {
                c.close();
            } catch (Throwable ignored) {
            }
        }
    }

    // ---------- 日志 ----------

    private static void logOnce(long t0) {
        long now = System.currentTimeMillis();
        boolean first;
        synchronized (LOCK) {
            first = !logged;
            logged = true;
            if (!first && now - lastLogAt < 60000) return;
            lastLogAt = now;
        }
        float[] tp = tpms();
        Log.i(TAG, "快照 " + (now - t0) + "ms volt=" + volt + " cabin=" + cabin
                + " tpms=" + tp[0] + "/" + tp[1] + "/" + tp[2] + "/" + tp[3]);
    }

    private static void fail(String msg) {
        lastError = msg;
        long now = System.currentTimeMillis();
        synchronized (LOCK) {
            if (now - lastLogAt < 60000) return;
            lastLogAt = now;
        }
        Log.w(TAG, "常驻代理不可用，回落一次性探针: " + msg);
    }
}
