package com.xiaopeng.clusterassist;

import android.os.Handler;
import android.os.HandlerThread;
import android.util.Log;

import org.json.JSONObject;

/**
 * 超速氛围灯提醒：车速 > 限速 × (1 + 比例) 时，红色（索引 1）亮度 100/0 快闪；
 * 条件解除后恢复进入前的颜色/亮度/模式/开关。
 *
 * <p>数据来源：
 * <ul>
 *   <li>车速：车机 CarProperty {@code VCU_RAW_CAR_SPEED (0x21601225)}，走
 *       {@link CarBridge} 的 ICarProperty 反射通道；</li>
 *   <li>限速：{@link TlSource#lim()}，来自红绿灯 SDK 日志里的 {@code spd_limit}。</li>
 * </ul>
 *
 * <p>关键点：氛围灯原本关闭时也要能闪——先记下 enable=false，闪的时候强制打开，
 * 结束后先恢复颜色/亮度/模式，等 700ms 让颜色写入生效，最后再关回去。
 * 否则颜色写入会把灯重新点亮，恢复成"关"就会失败（实测踩过）。
 */
public final class OverspeedAmbient {
    private static final String TAG = "P7AtlGuard";
    private static final int IDLE_MS = 500;
    private static final int FLASH_MS = 250;

    private static HandlerThread th;
    private static Handler h;
    private static volatile Prefs prefs;
    private static volatile boolean running;
    private static volatile boolean alerting;
    private static volatile boolean flashOn;
    private static volatile long forcedUntil;
    private static int gen;
    private static AmbientCtl.State saved;

    private static volatile float lastSpeed = -1;
    private static volatile float lastCarSpeed = -1;
    private static volatile float lastLinkSpeed = -1;
    private static volatile long lastLogAt;
    private static volatile int lastLim;
    private static volatile long lastAt;
    private static volatile String note = "未启动";

    private static final Runnable tickR = new Runnable() {
        @Override public void run() { tick(); }
    };

    private OverspeedAmbient() { }

    public static synchronized void start(Prefs p) {
        prefs = p;
        if (running) return;
        running = true;
        alerting = false;
        flashOn = false;
        forcedUntil = 0;
        th = new HandlerThread("atl-guard");
        th.start();
        h = new Handler(th.getLooper());
        h.post(tickR);
        note = "已启动";
    }

    public static synchronized void updatePrefs(Prefs p) {
        prefs = p;
    }

    /** 停止轮询；如果正在红闪，先把原状态恢复再退出线程 */
    public static synchronized void stop() {
        running = false;
        final Handler hh = h;
        final HandlerThread tt = th;
        h = null;
        th = null;
        if (hh != null) {
            hh.post(new Runnable() {
                @Override public void run() {
                    if (alerting) restoreBlocking();
                    if (tt != null) tt.quitSafely();
                }
            });
        }
    }

    /** 调试：强制红闪 ms 毫秒（不受车速/限速影响） */
    public static void test(long ms) {
        forcedUntil = System.currentTimeMillis() + Math.max(1000, ms);
        note = "调试：强制红闪";
        // 不主动 post：下一次 tick（≤500ms）自然读到 forcedUntil，避免出现两条 tick 循环
    }

    /** 调试：立即结束红闪并恢复 */
    public static void cancel() {
        forcedUntil = 0;
        Handler hh = h;
        if (hh != null) {
            hh.post(new Runnable() {
                @Override public void run() { if (alerting) end(); }
            });
        }
    }

    /** 给设置页的状态文本 */
    public static String status() {
        float sp = lastSpeed;
        String sps = sp < 0 ? "—" : String.format("%.0f", sp);
        Prefs p = prefs;
        int pct = p == null ? 10 : p.atlTolPct;
        String lim = "无";
        if (lastLim > 0) {
            lim = lastLim + " km/h（>" + Math.round(lastLim * (1 + pct / 100f)) + " 触发）";
        }
        AmbientCtl.State s = AmbientCtl.snapshot();
        StringBuilder b = new StringBuilder();
        b.append("车速 ").append(sps).append(" km/h")
                .append("（CarProperty ").append(lastCarSpeed < 0 ? "无" : String.format(java.util.Locale.US, "%.0f", lastCarSpeed))
                .append(" / 状态流 ").append(lastLinkSpeed < 0 ? "无" : String.format(java.util.Locale.US, "%.0f", lastLinkSpeed))
                .append("）   限速 ").append(lim);
        b.append("\n状态：").append(alerting ? "红闪中" : note);
        b.append("\n氛围灯：").append(s.ok ? s.toString() : "读取失败");
        String err = AmbientCtl.lastError();
        if (err != null) b.append("\n最近错误：").append(err);
        return b.toString();
    }

    /** 仪表状态流里的 TSR 限速（daemon 读 ECluster get_host_espeed_limit） */
    private static int linkLimit() {
        try {
            String raw = IcLink.statusJson();
            if (raw == null) return 0;
            JSONObject o = new JSONObject(raw);
            return o.optInt("lim", 0);
        } catch (Throwable ignored) {
            return 0;
        }
    }

    /** 仪表状态流里的车速（daemon 的 DBus 快通道，2s 一帧） */
    private static float linkSpeed() {
        try {
            String raw = IcLink.statusJson();
            if (raw == null) return -1;
            JSONObject o = new JSONObject(raw);
            if (!o.has("speed")) return -1;
            return (float) o.optDouble("speed", -1);
        } catch (Throwable ignored) {
            return -1;
        }
    }

    private static void tick() {
        if (!running) return;
        Prefs p = prefs;
        long now = System.currentTimeMillis();
        Float sp = CarBridge.readSpeed();
        lastCarSpeed = sp == null ? -1 : sp;
        lastLinkSpeed = linkSpeed();
        // 普通 App uid 读 CarProperty 会被 CarPermissionManager 拒；失败就退回仪表状态流
        lastSpeed = sp != null ? sp : lastLinkSpeed;
        int linkLim = linkLimit();
        lastLim = linkLim > 0 ? linkLim : TlSource.lim();   // 仪表 TSR 优先，红绿灯 spd_limit 兜底
        if (now - lastLogAt >= 2000) {
            lastLogAt = now;
            Log.i(TAG, String.format(java.util.Locale.US,
                    "speed car=%s link=%s use=%.1f lim=%d linkLim=%d tlActive=%s ageMs=%d err=%s",
                    lastCarSpeed < 0 ? "null" : String.format(java.util.Locale.US, "%.1f", lastCarSpeed),
                    lastLinkSpeed < 0 ? "null" : String.format(java.util.Locale.US, "%.1f", lastLinkSpeed),
                    lastSpeed, lastLim, linkLim, TlSource.active(), IcLink.statusAgeMs(), CarBridge.lastError()));
        }
        lastAt = now;

        boolean force = now < forcedUntil;
        // 按比例：限速 80 + 10% => 88 才触发
        float cap = lastLim * (1f + (p == null ? 0 : p.atlTolPct) / 100f);
        boolean over = force || (p != null && p.atlAlert && lastLim > 0
                && lastSpeed > cap);

        if (over) {
            if (!alerting) begin();
            flash();
        } else if (alerting) {
            end();
        }

        Handler hh = h;
        if (hh != null) {
            hh.removeCallbacks(tickR);   // 保证任何时刻只有一条 tick 循环
            hh.postDelayed(tickR, alerting ? FLASH_MS : IDLE_MS);
        }
    }

    private static synchronized void begin() {
        alerting = true;
        flashOn = true;
        gen++;
        saved = AmbientCtl.snapshot();
        AmbientCtl.setType("mono");
        AmbientCtl.setMode("stable");
        AmbientCtl.setColor(1);          // 1 = 红
        AmbientCtl.setBright(100);
        AmbientCtl.setEnable(true);
        note = "红闪中";
        Log.i(TAG, "开始红闪，原状态=" + (saved.ok ? saved.toString() : "未知"));
    }

    private static void flash() {
        flashOn = !flashOn;
        AmbientCtl.setBright(flashOn ? 100 : 0);
    }

    private static synchronized void end() {
        alerting = false;
        final int g = ++gen;
        final AmbientCtl.State s = saved;
        saved = null;
        note = "已恢复";
        if (s == null || !s.ok) return;
        AmbientCtl.setBright(s.bright);
        AmbientCtl.setColor(s.color);
        AmbientCtl.setType(s.type);
        AmbientCtl.setMode(s.mode);
        final Handler hh = h;
        Runnable enable = new Runnable() {
            @Override public void run() {
                synchronized (OverspeedAmbient.class) {
                    if (g == gen) AmbientCtl.setEnable(s.enable);
                }
            }
        };
        if (hh != null) hh.postDelayed(enable, 700);
        else enable.run();
        Log.i(TAG, "结束红闪，恢复=" + s);
    }

    /** 线程退出前同步恢复（运行在 guard 线程） */
    private static void restoreBlocking() {
        alerting = false;
        gen++;
        AmbientCtl.State s = saved;
        saved = null;
        if (s == null || !s.ok) return;
        AmbientCtl.setBright(s.bright);
        AmbientCtl.setColor(s.color);
        AmbientCtl.setType(s.type);
        AmbientCtl.setMode(s.mode);
        try { Thread.sleep(700); } catch (InterruptedException ignored) { }
        AmbientCtl.setEnable(s.enable);
        note = "已恢复";
    }
}
