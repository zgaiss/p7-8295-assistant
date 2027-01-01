package com.xiaopeng.clusterassist;

import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.util.Log;

import dalvik.system.DexClassLoader;

import java.io.File;
import java.lang.reflect.Method;
import java.util.Locale;

/**
 * 车机近百公里平均能耗（与车机「车控 → 车辆 → 能耗曲线」同一个数）。
 *
 * 车机 VHAL 只给了 VCU_VEHELC_CONSP_AVG / CONSP_100M 两个能耗属性，没有「近 2.5 / 20 /
 * 100km」三档；三档是 PowerCenter 进程自己算的，只通过它家 SDK 暴露：
 * PowerCenterManager.getConsumptionAverage_100()（实测 13.846，界面显示 13.8）。
 *
 * 这里不把整包 60MB 的 SDK 打进 APK：后台线程用 DexClassLoader 直接加载系统里
 * PowerCenter 的 APK，反射调它的客户端（车机上 app_process 探针已验证这条路径
 * 能取到正确值）。取不到（服务没连上 / 无数据 / 异常）时不更新，fresh() 过期后
 * 仪表会自动退回本地平均能耗（见 instrument/ext.go 的 avg100 与 dynrange.go）。
 */
public final class DynEnergy {

    private static final String TAG = "P7DynEnergy";
    private static final String PKG = "com.xiaopeng.powercenter";
    private static final String SDK_CLASS = "com.xiaopeng.smartcontrol.sdk.client.CarControlSDK";
    /** 有效范围 kWh/100km。车机无数据时接口会回 0 / -1 / 82.3 之类占位值，一律当无效 */
    private static final float VALID_MIN = 1f;
    private static final float VALID_MAX = 60f;
    private static final long FRESH_MS = 60000;
    private static final long LOOP_MS = 6000;
    private static final long INIT_RETRY_MS = 30000;

    private static volatile boolean started;
    private static volatile float value = -1f;
    private static volatile long valueAt;
    private static volatile String lastErr = "";

    private static Object pm;
    private static Method mAvg100;
    private static long lastInitTry;
    private static long lastLogAt;

    private DynEnergy() {
    }

    /** 启动取数线程（重复调用安全）。只在「动态续航 + 车机近百公里」开启时才需要调用。 */
    public static synchronized void start(Context ctx) {
        if (started) return;
        started = true;
        final Context app = ctx.getApplicationContext();
        Thread t = new Thread(new Runnable() {
            @Override public void run() {
                try {
                    android.os.Looper.prepare();
                } catch (Throwable ignored) { }
                while (true) {
                    try {
                        pollOnce(app);
                    } catch (Throwable e) {
                        lastErr = String.valueOf(e);
                        logThrottled("轮询异常: " + e);
                    }
                    try {
                        Thread.sleep(LOOP_MS);
                    } catch (InterruptedException e) {
                        return;
                    }
                }
            }
        }, "p7-dynenergy");
        t.setDaemon(true);
        t.start();
        Log.i(TAG, "启动车机近百公里能耗轮询");
    }

    /** 最近一次取到的有效值（kWh/100km），没有返回 -1 */
    public static float value() {
        return value;
    }

    /** 最近一次取到有效值的时间（毫秒），没有返回 0 */
    public static long valueAt() {
        return valueAt;
    }

    /** 当前值是否新鲜（60 秒内取到过有效值） */
    public static boolean fresh() {
        return valueAt > 0 && System.currentTimeMillis() - valueAt < FRESH_MS;
    }

    public static String lastError() {
        return lastErr;
    }

    private static void pollOnce(Context app) throws Exception {
        long now = System.currentTimeMillis();
        if (pm == null) {
            if (now - lastInitTry < INIT_RETRY_MS) return;
            lastInitTry = now;
            initSdk(app);
            if (pm == null) return;
        }
        Object r = mAvg100.invoke(pm);
        if (!(r instanceof Number)) return;
        float v = ((Number) r).floatValue();
        if (v > VALID_MIN && v < VALID_MAX) {
            boolean changed = Math.abs(v - value) >= 0.05f;
            value = v;
            valueAt = now;
            lastErr = "";
            if (changed) {
                Log.i(TAG, String.format(Locale.ROOT, "近百公里平均能耗 %.3f", v));
            }
        } else {
            // 0 / -1 / 82.3 等占位值：不更新时间戳，60 秒后 fresh() 过期，仪表自动退回本地平均能耗
            logThrottled("接口返回无效值 " + v);
        }
    }

    private static void initSdk(Context app) {
        try {
            ApplicationInfo ai = app.getPackageManager().getApplicationInfo(PKG, 0);
            File dexOut = new File(app.getCodeCacheDir(), "p7dyn");
            if (!dexOut.exists()) dexOut.mkdirs();
            DexClassLoader cl = new DexClassLoader(ai.sourceDir, dexOut.getAbsolutePath(),
                    null, app.getClassLoader());
            Class<?> sdkC = cl.loadClass(SDK_CLASS);
            Object s = sdkC.getMethod("getInstance").invoke(null);
            sdkC.getMethod("init", Context.class).invoke(s, app);
            Object p = sdkC.getMethod("getPowerCenterManager").invoke(s);
            if (p == null) {
                lastErr = "getPowerCenterManager=null";
                logThrottled(lastErr);
                return;
            }
            Method m = p.getClass().getMethod("getConsumptionAverage_100");
            pm = p;
            mAvg100 = m;
            Log.i(TAG, "PowerCenter SDK 已加载: " + ai.sourceDir);
        } catch (Throwable t) {
            pm = null;
            mAvg100 = null;
            lastErr = String.valueOf(t);
            logThrottled("初始化失败: " + t);
        }
    }

    private static void logThrottled(String msg) {
        long now = System.currentTimeMillis();
        if (now - lastLogAt < 60000) return;
        lastLogAt = now;
        Log.w(TAG, msg);
    }
}
