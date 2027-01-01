package com.xiaopeng.clusterassist;

import android.content.Context;
import android.content.SharedPreferences;

/**
 * 车机端设置：全部落在 SharedPreferences，序列化成仪表 /data/p7assist/config.json。
 * 开关位与仪表端 mask 一致（见 README），方便排障。
 */
public class Prefs {
    public static final String SP = "p7native";

    public boolean master = true;
    public boolean tpmsP = true;   // 胎压 / 胎温（P 档）
    public boolean tpmsD = true;   // 胎压 / 胎温（D 档）
    public boolean volt = false;
    public boolean cabin = false;
    public boolean bsd = true;
    /** 胎压数据源：false=仪表总线（0.1 bar，默认）；true=车机 CarProperty（kPa，0.01 bar） */
    public boolean tpmsHi = false;
    public boolean nav = true;
    /** 歌词：从车机 MediaSession 的 lyricInfo 里取，推给仪表显示 */
    public boolean lyric = true;
    /** 红绿灯读秒：从「红绿灯领航」(com.xiaopeng.light) 的 SDK 日志里取相位，推给仪表画在胶囊位 */
    public boolean tl = true;
    /** 调试：不读真实日志，本地循环造红/绿/黄相位，停车时也能看版式与读秒 */
    public boolean tlDemo = false;
    /** 每次上车（车机开机/屏幕点亮）自动重启红绿灯 App，恢复它的 SDK 日志 */
    public boolean tlAutoRestart = false;
    /** 瞬时功率条：仪表本地 DBus 直读功率，画在左侧窄条（数字+单位+能量柱+括号槽） */
    public boolean pwrBar = false;
    /** 动态续航：右下角按 剩余电量÷平均能耗 估算 */
    public boolean dynRange = false;
    /** 电池标称容量（kWh）：旧字段，保留兼容（新逻辑用 wltpFullKm 反推） */
    public float battKwh = 0f; // 0 = 未填，仪表回退到满电续航推算
    /** 满电时原厂 WLTP 续航（km）：用户按自己车填（如 411），用于反推电池容量 */
    public float wltpFullKm = 480f;
    /** 电池损耗 0~0.3：实际可用 = 标称 × (1-损耗) */
    public float battDegrade = 0f;
    /** 以实测容量为准（自动校准） */
    public boolean dynAutoCal = true;
    /** 24 小时制显示位置：动态续航整体右移 70px 与原厂 WLTP 对齐 */
    public boolean dynPos24 = false;
    /** 动态续航显示在底部数据行（占用 4 槽之一），打开后关闭原厂续航上方显示 */
    public boolean dynBottom = false;
    /** 动态续航平均能耗改用「车机近百公里平均能耗」（false=仪表平均能耗，默认） */
    public boolean dynCar100 = false;
    /** 地图卡片整块重绘（实验）：原厂右侧卡片选「地图」时右侧整块铺地图 + 直通原厂 UI；开启前有免责声明 */
    public boolean mapRedraw = false;
    /** 四角 R 角遮罩：屏幕四角圆角外涂黑（还原实车屏幕圆角；黑白两种模式都适配） */
    public boolean cornerMask = true;
    /** 功率条放右侧（默认左侧） */
    public boolean pwrRight = false;
    /** 海拔高度仪：车机 GPS 高程，经长连接推仪表画在屏幕边缘 */
    public boolean alt = false;
    /** 海拔放左侧（默认右侧，与功率条默认对面） */
    public boolean altLeft = false;
    /** 仪表硬件性能调试窗（帧率/绘制耗时/CPU/内存/温度） */
    public boolean perfDebug = false;
    /** 歌词改到仪表底部中央（原行程行位置）：只显示两行、不显示歌名，且行程行让位 */
    public boolean lyricBottom = false;
    /** 左上歌词三行滚动 + 当前行跑马灯；关掉恢复旧版静态布局 */
    public boolean lyricScroll = true;
    /** 底部音乐卡（歌名/歌手 + 三行歌词，自动左右）；关掉回旧版左上角可拖拽歌词 */
    public boolean lyricCard = true;
    /** 音乐卡默认放左侧（导航显示时自动放对面，此项不生效） */
    public boolean lyricLeft = true;
    /** 导航两张卡放左侧（默认右侧）；弹窗避让跟着实际侧别走 */
    public boolean navLeft = false;
    /** 原厂弹窗避让：仪表按 ECluster DBus 的左/右弹窗事件隐藏同侧歌词/导航卡 */
    public boolean popupHide = true;
    /** 歌词块背景卡片：颜色跟随车机中控播放条底色，昼夜自动切换 */
    public boolean lyricBg = false;
    /** 暂停播放时整块隐藏歌词（默认关：暂停后停在最后一句） */
    public boolean lyricHideOnPause = false;
    /** 左上角歌词块内文字居中排布（默认左对齐） */
    public boolean lyricCenter = false;
    /** 锁定歌词位置：锁定后画布上无法拖动，防止翻设置页时误触改位置。纯车机端状态，不下发仪表 */
    public boolean lyricLock = false;
    /** 充电时用整屏充电页替代原厂充电界面 */
    public boolean chargePage = false;
    /** 充电页调试：驻车/未插枪也强制显示充电页，用演示数值 */
    public boolean chargeDebug = false;
    /** 警示条预览：把 16 条充电警示轮播一遍，仅调试用 */
    public boolean chargeWarnPreview = false;
    /** 8 态轮播：每 6 秒换一个充电界面态，仅调试用 */
    public boolean chargeStatePreview = false;
    public boolean tripDist = true;
    public boolean tripTime = true;
    public boolean tripSpeed = true;
    public boolean tripKwh = true;
    public boolean debug = false;

    /** 底部中央 4 项：odo/tripKm/tripMin/tripAvg/tripKwh/soc/range/outside，空字符串=不显示 */
    public String[] bottomItems = {"odo", "tripKm", "tripAvg", "tripKwh"};

    public float zoomSpeed = 60f;
    public float zoomMs = 4000f;
    public String dayNight = "auto";   // auto | day | night
    public float scale = 1.0f;
    public int dx = 0;
    public int dy = 0;
    /** 左上角歌词块拖动位置（仪表绝对像素偏移，0/0=原左上角）。仅「歌词显示在下方」关闭时生效。 */
    public int lyricPosX = 0;
    public int lyricPosY = 0;
    /** 左上角歌词块整体缩放，1.0 = 原始；仪表端与预览都按这个比例算包围盒 */
    public float lyricScale = 1f;
    /** 底部音乐卡字体等比缩放：0.8~1.3，1=默认；卡片位置不变 */
    public float lyricCardScale = 1f;
    public int extTtl = 120000;

    // 仪表连接
    public String host = "172.20.1.40";
    public int port = 2221;
    public String user = "root";
    public String pass = "";

    // 数据桥
    public boolean bridge = true;      // 是否把电压/导航/日夜推到仪表

    /** 仪表端运行态长连接端口（与 config.json 的 link.port 一致；HTTP，只走内存） */
    public int linkPort = 9003;
    public static Prefs load(Context c) {
        SharedPreferences sp = c.getSharedPreferences(SP, Context.MODE_PRIVATE);
        Prefs p = new Prefs();
        p.master = sp.getBoolean("master", true);
        p.tpmsP = sp.getBoolean("tpmsP", true);
        p.tpmsD = sp.getBoolean("tpmsD", true);
        p.volt = sp.getBoolean("volt", false);
        // 电压原来读不到（普通 uid 被 CarPermissionManager 拒），一直是关的；
        // 现在本地 adb 通道已打通（实测能读到 14.x V），所以再做一次一次性迁移：
        // 只有从没打开过的机器会被置为开，用户之后手动关掉仍然生效。
        if (!sp.getBoolean("voltOnAdb", false)) {
            p.volt = true;
        }
        p.cabin = sp.getBoolean("cabin", false);
        p.bsd = sp.getBoolean("bsd", true);
        p.tpmsHi = sp.getBoolean("tpmsHi", false);
        p.nav = sp.getBoolean("nav", true);
        p.lyric = sp.getBoolean("lyric", true);
        p.tl = sp.getBoolean("tl", true);
        p.tlDemo = sp.getBoolean("tlDemo", false);
        p.tlAutoRestart = sp.getBoolean("tlAutoRestart", false);
        p.pwrBar = sp.getBoolean("pwrBar", false);
        p.dynRange = sp.getBoolean("dynRange", false);
        p.battKwh = sp.getFloat("battKwh", 0f);
        p.wltpFullKm = sp.getFloat("wltpFullKm", 480f);
        p.battDegrade = sp.getFloat("battDegrade", 0f);
        p.dynAutoCal = sp.getBoolean("dynAutoCal", true);
        p.dynPos24 = sp.getBoolean("dynPos24", false);
        p.dynBottom = sp.getBoolean("dynBottom", false);
        p.dynCar100 = sp.getBoolean("dynCar100", false);
        p.mapRedraw = sp.getBoolean("mapRedraw", false);
        p.cornerMask = sp.getBoolean("cornerMask", true);
        p.pwrRight = sp.getBoolean("pwrRight", false);
        p.alt = sp.getBoolean("alt", false);
        p.altLeft = sp.getBoolean("altLeft", false);
        p.perfDebug = sp.getBoolean("perfDebug", false);
        p.lyricBottom = sp.getBoolean("lyricBottom", false);
        p.lyricScroll = sp.getBoolean("lyricScroll", true);
        p.lyricCard = sp.getBoolean("lyricCard", true);
        p.lyricLeft = sp.getBoolean("lyricLeft", true);
        p.navLeft = sp.getBoolean("navLeft", false);
        p.popupHide = sp.getBoolean("popupHide", true);
        p.lyricBg = sp.getBoolean("lyricBg", false);
        p.lyricHideOnPause = sp.getBoolean("lyricHideOnPause", false);
        p.lyricCenter = sp.getBoolean("lyricCenter", false);
        p.lyricLock = sp.getBoolean("lyricLock", false);
        p.chargePage = sp.getBoolean("chargePage", false);
        p.chargeDebug = sp.getBoolean("chargeDebug", false);
        p.chargeWarnPreview = sp.getBoolean("chargeWarnPreview", false);
        p.chargeStatePreview = sp.getBoolean("chargeStatePreview", false);
        p.tripDist = sp.getBoolean("tripDist", true);
        p.tripTime = sp.getBoolean("tripTime", true);
        p.tripSpeed = sp.getBoolean("tripSpeed", true);
        p.tripKwh = sp.getBoolean("tripKwh", true);
        p.debug = sp.getBoolean("debug", false);
        String bottom = sp.getString("bottomItems", "");
        if (bottom != null && bottom.length() > 0) {
            String[] a = bottom.split(",", -1);
            String[] d = {"odo", "tripKm", "tripAvg", "tripKwh"};
            for (int i = 0; i < 4; i++) if (i < a.length) d[i] = a[i];
            p.bottomItems = d;
        }
        p.zoomSpeed = sp.getFloat("zoomSpeed", 60f);
        p.zoomMs = sp.getFloat("zoomMs", 4000f);
        p.dayNight = sp.getString("dayNight", "auto");
        p.scale = sp.getFloat("scale", 1f);
        p.dx = sp.getInt("dx", 0);
        p.dy = sp.getInt("dy", 0);
        p.lyricPosX = sp.getInt("lyricPosX", 0);
        p.lyricPosY = sp.getInt("lyricPosY", 0);
        p.lyricScale = sp.getFloat("lyricScale", 1f);
        p.lyricCardScale = sp.getFloat("lyricCardScale", 1f);
        p.extTtl = Math.max(120000, sp.getInt("extTtl", 120000));
        p.host = sp.getString("host", "172.20.1.40");
        p.port = sp.getInt("port", 2221);
        p.user = sp.getString("user", "root");
        p.pass = sp.getString("pass", "");
        p.bridge = sp.getBoolean("bridge", true);
        p.linkPort = sp.getInt("linkPort", 9003);
        return p;
    }

    public void save(Context c) {
        SharedPreferences.Editor e = c.getSharedPreferences(SP, Context.MODE_PRIVATE).edit();
        e.putBoolean("master", master);
        e.putBoolean("tpmsP", tpmsP);
        e.putBoolean("tpmsD", tpmsD);
        e.putBoolean("volt", volt);
        e.putBoolean("voltDefaultOn", true);
        e.putBoolean("voltOnAdb", true);
        e.putBoolean("cabin", cabin);
        e.putBoolean("bsd", bsd);
        e.putBoolean("tpmsHi", tpmsHi);
        e.putBoolean("nav", nav);
        e.putBoolean("lyric", lyric);
        e.putBoolean("tl", tl);
        e.putBoolean("tlDemo", tlDemo);
        e.putBoolean("tlAutoRestart", tlAutoRestart);
        e.putBoolean("pwrBar", pwrBar);
        e.putBoolean("dynRange", dynRange);
        e.putFloat("battKwh", battKwh);
        e.putFloat("wltpFullKm", wltpFullKm);
        e.putFloat("battDegrade", battDegrade);
        e.putBoolean("dynAutoCal", dynAutoCal);
        e.putBoolean("dynPos24", dynPos24);
        e.putBoolean("dynBottom", dynBottom);
        e.putBoolean("dynCar100", dynCar100);
        e.putBoolean("mapRedraw", mapRedraw);
        e.putBoolean("cornerMask", cornerMask);
        e.putBoolean("pwrRight", pwrRight);
        e.putBoolean("alt", alt);
        e.putBoolean("altLeft", altLeft);
        e.putBoolean("perfDebug", perfDebug);
        e.putBoolean("lyricBottom", lyricBottom);
        e.putBoolean("lyricScroll", lyricScroll);
        e.putBoolean("lyricCard", lyricCard);
        e.putBoolean("lyricLeft", lyricLeft);
        e.putBoolean("navLeft", navLeft);
        e.putBoolean("popupHide", popupHide);
        e.putBoolean("lyricBg", lyricBg);
        e.putBoolean("lyricHideOnPause", lyricHideOnPause);
        e.putBoolean("lyricCenter", lyricCenter);
        e.putBoolean("lyricLock", lyricLock);
        e.putBoolean("chargePage", chargePage);
        e.putBoolean("chargeDebug", chargeDebug);
        e.putBoolean("chargeWarnPreview", chargeWarnPreview);
        e.putBoolean("chargeStatePreview", chargeStatePreview);
        e.putBoolean("tripDist", tripDist);
        e.putBoolean("tripTime", tripTime);
        e.putBoolean("tripSpeed", tripSpeed);
        e.putBoolean("tripKwh", tripKwh);
        e.putBoolean("debug", debug);
        e.putString("bottomItems", bottomCsv());
        e.putFloat("zoomSpeed", zoomSpeed);
        e.putFloat("zoomMs", zoomMs);
        e.putString("dayNight", dayNight);
        e.putFloat("scale", scale);
        e.putInt("dx", dx);
        e.putInt("dy", dy);
        e.putInt("lyricPosX", lyricPosX);
        e.putInt("lyricPosY", lyricPosY);
        e.putFloat("lyricScale", lyricScale);
        e.putFloat("lyricCardScale", lyricCardScale);
        e.putInt("extTtl", extTtl);
        e.putString("host", host);
        e.putInt("port", port);
        e.putString("user", user);
        e.putString("pass", pass);
        e.putBoolean("bridge", bridge);
        e.putInt("linkPort", linkPort);
        e.apply();
    }

    public Prefs copy() {
        Prefs p = new Prefs();
        p.master = master; p.tpmsP = tpmsP; p.tpmsD = tpmsD; p.volt = volt; p.cabin = cabin;
        p.bsd = bsd; p.nav = nav; p.lyric = lyric; p.lyricBottom = lyricBottom; p.lyricScroll = lyricScroll; p.lyricCard = lyricCard; p.lyricLeft = lyricLeft; p.navLeft = navLeft; p.popupHide = popupHide; p.lyricBg = lyricBg; p.lyricHideOnPause = lyricHideOnPause; p.lyricCenter = lyricCenter; p.lyricLock = lyricLock; p.chargePage = chargePage; p.chargeDebug = chargeDebug; p.chargeWarnPreview = chargeWarnPreview; p.chargeStatePreview = chargeStatePreview; p.tl = tl;
        p.tlDemo = tlDemo;
        p.tlAutoRestart = tlAutoRestart;
        p.pwrBar = pwrBar;
        p.pwrRight = pwrRight;
        p.alt = alt;
        p.altLeft = altLeft;
        // 动态续航：copy() 是手工逐字段复制的，漏一个字段就会让推给仪表的
        // config 永远是默认值（2026-12-09 踩过：开关打开了仪表毫无反应）
        p.dynRange = dynRange;
        p.battKwh = battKwh;
        p.wltpFullKm = wltpFullKm;
        p.battDegrade = battDegrade;
        p.dynAutoCal = dynAutoCal;
        p.dynPos24 = dynPos24;
        p.dynBottom = dynBottom;
        p.dynCar100 = dynCar100;
        p.mapRedraw = mapRedraw;
        p.cornerMask = cornerMask;
        p.perfDebug = perfDebug;
        p.tpmsHi = tpmsHi; p.tripDist = tripDist; p.tripTime = tripTime;
        p.tripSpeed = tripSpeed; p.tripKwh = tripKwh; p.debug = debug;
        p.bottomItems = bottomItems.clone();
        p.zoomSpeed = zoomSpeed; p.zoomMs = zoomMs; p.dayNight = dayNight;
        p.scale = scale; p.dx = dx; p.dy = dy;
        p.lyricPosX = lyricPosX; p.lyricPosY = lyricPosY; p.lyricScale = lyricScale;
        p.lyricCardScale = lyricCardScale;
        p.extTtl = extTtl;
        p.host = host; p.port = port; p.user = user; p.pass = pass; p.bridge = bridge;
        p.linkPort = linkPort;
        return p;
    }

    public int mask() {
        int m = 0;
        if (volt) m |= 1;
        if (tpmsP) m |= 2;
        if (bsd) m |= 4;
        if (debug) m |= 8;
        if (cabin) m |= 16;
        if (tripDist) m |= 32;
        if (tripTime) m |= 64;
        if (tripSpeed) m |= 128;
        if (tripKwh) m |= 256;
        if (tpmsD) m |= 512;
        if (nav) m |= 1024;
        if (tl) m |= 8192;
        if (lyricBg) m |= 16384;
        if (lyricHideOnPause) m |= 32768;
        if (lyricCenter) m |= 65536;
        if (chargePage) m |= 131072;
        if (chargeDebug) m |= 262144;
        if (chargeWarnPreview) m |= 524288;
        if (chargeStatePreview) m |= 1048576;
        if (popupHide) m |= 2097152;
        if (navLeft) m |= 4194304;
        if (lyricScroll) m |= 8388608;
        if (lyricCard) m |= 16777216;
        if (lyricLeft) m |= 33554432;
        return m;
    }

    /** 生成仪表端 config.json */
    public String toJson() {
        return "{"
                + "\"version\":1,"
                + "\"bsdSrc\":\"car\","
                + "\"enabled\":" + master + ","
                + "\"features\":{"
                + "\"tpmsP\":" + tpmsP + ","
                + "\"tpmsD\":" + tpmsD + ","
                + "\"volt\":" + volt + ","
                + "\"cabin\":" + cabin + ","
                + "\"bsd\":" + bsd + ","
                + "\"nav\":" + nav + ","
                + "\"lyric\":" + lyric + ","
                + "\"tl\":" + tl + ","
                + "\"lyricBottom\":" + lyricBottom + ","
                + "\"lyricScroll\":" + lyricScroll + ","
                + "\"lyricCard\":" + lyricCard + ","
                + "\"popupHide\":" + popupHide + ","
                + "\"lyricBg\":" + lyricBg + ","
                + "\"lyricHideOnPause\":" + lyricHideOnPause + ","
                + "\"lyricCenter\":" + lyricCenter + ","
                + "\"chargePage\":" + chargePage + ","
                + "\"chargeDebug\":" + chargeDebug + ","
                + "\"chargeWarnPreview\":" + chargeWarnPreview + ","
                + "\"chargeStatePreview\":" + chargeStatePreview + ","
                + "\"trip\":{\"dist\":" + tripDist + ",\"time\":" + tripTime
                + ",\"speed\":" + tripSpeed + ",\"kwh\":" + tripKwh + "},"
                + "\"pwrBar\":" + pwrBar + ","
                + "\"dynRange\":" + dynRange + ","
                + "\"battKwh\":" + battKwh + ","
                + "\"wltpFullKm\":" + wltpFullKm + ","
                + "\"battDegrade\":" + battDegrade + ","
                + "\"dynAutoCal\":" + dynAutoCal + ","
                + "\"dynPos24\":" + dynPos24 + ","
                + "\"dynBottom\":" + dynBottom + ","
                + "\"dynCar100\":" + dynCar100 + ","
                + "\"mapRedraw\":" + mapRedraw + ","
                + "\"cornerMask\":" + cornerMask + ","
                + "\"pwrLeft\":" + (!pwrRight) + ","
                + "\"alt\":" + alt + ","
                + "\"altLeft\":" + altLeft + ","
                + "\"perfDebug\":" + perfDebug + ","
                + "\"debug\":" + debug + "},"
                + "\"zoom\":{\"speed\":" + fmt(zoomSpeed) + ",\"ms\":" + fmt(zoomMs) + "},"
                + "\"dayNight\":\"" + dayNight + "\","
                + "\"navLeft\":" + navLeft + ","
                + "\"lyricLeft\":" + lyricLeft + ","
                + "\"bottom\":[" + bottomJson() + "],"
                + "\"layout\":{\"dx\":" + dx + ",\"dy\":" + dy + ",\"scale\":" + fmt(scale) + "},"
                + "\"lyricPos\":{\"dx\":" + lyricPosX + ",\"dy\":" + lyricPosY
                + ",\"scale\":" + String.format(java.util.Locale.ROOT, "%.2f", lyricScale) + "},"
                + "\"lyricCardScale\":" + String.format(java.util.Locale.ROOT, "%.2f", lyricCardScale) + ","
                // 运行态长连接（ext 内存直达 + 状态回推）。enable 恒为 true：车机是否推数据
                // 由「数据桥」总开关控制，这里只决定仪表是否监听 :9003。
                + "\"link\":{\"enable\":true,\"port\":" + linkPort + "},"
                + "\"ext\":{\"ttlMs\":" + extTtl + "}"
                + "}";
    }

    private String bottomCsv() {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < bottomItems.length; i++) {
            if (i > 0) b.append(',');
            b.append(bottomItems[i]);
        }
        return b.toString();
    }

    private String bottomJson() {
        StringBuilder b = new StringBuilder();
        for (int i = 0; i < bottomItems.length; i++) {
            if (i > 0) b.append(',');
            b.append('"').append(bottomItems[i]).append('"');
        }
        return b.toString();
    }

    private static String fmt(float f) {
        if (f == Math.round(f)) return String.valueOf((int) f);
        return String.format(java.util.Locale.ROOT, "%.1f", f);
    }
}
