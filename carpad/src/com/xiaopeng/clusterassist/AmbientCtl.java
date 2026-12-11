package com.xiaopeng.clusterassist;

import android.os.IBinder;
import android.util.Log;

import java.lang.reflect.Method;

/**
 * 氛围灯（ATL）控制。
 *
 * <p>通道与实测结论（2026-12-11，E28U）：
 * <pre>
 * ServiceManager("XuiServiceManager")
 *   → IXUIService.getXUIService("ambient")
 *   → IAmbient.setAmbientLightMonoColor("all", 1..20)
 * </pre>
 *
 * <p>只有 20 个预定义色（0 与 21+ 返回 -1）；RGB 被车型配置
 * isSupportAtlRgbColor=false 在服务端拒掉，这里不做无用的尝试。
 *
 * <p>所有调用失败只记录 lastError，不抛异常：氛围灯是锦上添花，
 * 不能因为它把投放主流程带崩。
 */
public final class AmbientCtl {
    private static final String TAG = "P7Atl";
    private static final String XUI = "XuiServiceManager";
    private static final String PART = "all";

    private static Object api;
    private static ClassLoader cl;
    private static Method mGetEnable, mSetEnable, mGetColor, mSetColor,
            mGetBright, mSetBright, mGetMode, mSetMode, mGetType, mSetType;
    private static String lastErr = "未初始化";
    private static long lastTry;

    private AmbientCtl() { }

    /** 最近一次失败原因；null 表示最近一次调用成功 */
    public static String lastError() {
        return lastErr;
    }

    private static ClassLoader loader() {
        if (cl != null) return cl;
        try {
            cl = new dalvik.system.PathClassLoader(
                    "/system/framework/com.xiaopeng.xuimanager.jar",
                    AmbientCtl.class.getClassLoader());
            cl.loadClass("com.xiaopeng.xuimanager.IXUIService");
        } catch (Throwable t) {
            cl = AmbientCtl.class.getClassLoader();
        }
        return cl;
    }

    private static synchronized Object api() {
        if (api != null) return api;
        long now = System.currentTimeMillis();
        if (now - lastTry < 3000) return null;   // 失败后 3 秒内不反复重试
        lastTry = now;
        try {
            ClassLoader l = loader();
            IBinder xui = (IBinder) Class.forName("android.os.ServiceManager")
                    .getMethod("getService", String.class).invoke(null, XUI);
            if (xui == null) {
                lastErr = "XuiServiceManager 不存在";
                return null;
            }
            Object ixui = l.loadClass("com.xiaopeng.xuimanager.IXUIService$Stub")
                    .getMethod("asInterface", IBinder.class).invoke(null, xui);
            Object amb = l.loadClass("com.xiaopeng.xuimanager.IXUIService")
                    .getMethod("getXUIService", String.class).invoke(ixui, "ambient");
            if (!(amb instanceof IBinder)) {
                lastErr = "ambient 服务不存在";
                return null;
            }
            Object stub = l.loadClass("com.xiaopeng.xuimanager.ambient.IAmbient$Stub")
                    .getMethod("asInterface", IBinder.class).invoke(null, amb);
            Class<?> i = l.loadClass("com.xiaopeng.xuimanager.ambient.IAmbient");
            mGetEnable = i.getMethod("getAmbientLightEnable");
            mSetEnable = i.getMethod("setAmbientLightEnable", boolean.class);
            mGetColor = i.getMethod("getAmbientLightMonoColor", String.class);
            mSetColor = i.getMethod("setAmbientLightMonoColor", String.class, int.class);
            mGetBright = i.getMethod("getAmbientLightBright", String.class);
            mSetBright = i.getMethod("setAmbientLightBright", String.class, int.class);
            mGetMode = i.getMethod("getAmbientLightMode", String.class);
            mSetMode = i.getMethod("setAmbientLightMode", String.class, String.class);
            mGetType = i.getMethod("getAmbientLightColorType", String.class);
            mSetType = i.getMethod("setAmbientLightColorType", String.class, String.class);
            api = stub;
            lastErr = null;
            Log.i(TAG, "IAmbient 就绪");
            return api;
        } catch (Throwable t) {
            lastErr = shortErr(t);
            Log.w(TAG, "拿 IAmbient 失败: " + lastErr);
            return null;
        }
    }

    private static String shortErr(Throwable t) {
        Throwable c = t.getCause() != null ? t.getCause() : t;
        String s = c.getClass().getSimpleName();
        if (c.getMessage() != null) s += ": " + c.getMessage();
        return s.length() > 160 ? s.substring(0, 160) : s;
    }

    /** 一次读全：开关、颜色索引、亮度、模式、颜色类型 */
    public static final class State {
        public boolean enable;
        public int color;
        public int bright;
        public String mode = "stable";
        public String type = "mono";
        public boolean ok;

        @Override public String toString() {
            return (enable ? "开" : "关") + " / 颜色 " + color + " / 亮度 " + bright
                    + " / " + mode + " / " + type;
        }
    }

    public static State snapshot() {
        State s = new State();
        Object a = api();
        if (a == null) return s;
        try {
            s.enable = (Boolean) mGetEnable.invoke(a);
            s.color = (Integer) mGetColor.invoke(a, PART);
            s.bright = (Integer) mGetBright.invoke(a, PART);
            s.mode = (String) mGetMode.invoke(a, PART);
            s.type = (String) mGetType.invoke(a, PART);
            s.ok = true;
            lastErr = null;
        } catch (Throwable t) {
            lastErr = shortErr(t);
        }
        return s;
    }

    public static boolean setEnable(boolean on) {
        return call(mSetEnable, on);
    }

    public static boolean setColor(int idx) {
        return call(mSetColor, PART, idx);
    }

    public static boolean setBright(int v) {
        return call(mSetBright, PART, v);
    }

    public static boolean setMode(String mode) {
        return call(mSetMode, PART, mode);
    }

    public static boolean setType(String type) {
        return call(mSetType, PART, type);
    }

    private static boolean call(Method m, Object... args) {
        Object a = api();
        if (a == null || m == null) return false;
        try {
            Object r = m.invoke(a, args);
            if (r instanceof Integer && ((Integer) r) < 0) {
                lastErr = "rc=" + r;
                return false;
            }
            lastErr = null;
            return true;
        } catch (Throwable t) {
            lastErr = shortErr(t);
            Log.w(TAG, "调用失败: " + lastErr);
            return false;
        }
    }
}
