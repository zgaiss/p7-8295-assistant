package com.xiaopeng.clusterassist;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.view.View;

/**
 * 设置页「仪表布局示意」。
 *
 * <p>按当前开关画一张 1920×615 的线框预览：车模、左右卡、胎压、底栏、歌词、海拔/功率条、
 * 盲区弧线的大致位置来自仪表端绘制代码的比例，不是实车抓帧，也不追求像素级对齐。</p>
 */
public class InstrumentPreview extends View {
    private static final int W = 1920, H = 720;

    private final Prefs p;
    private final boolean night;
    private final Paint fill = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint line = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint text = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint small = new Paint(Paint.ANTI_ALIAS_FLAG);

    public InstrumentPreview(Context c, Prefs p, boolean night) {
        super(c);
        this.p = p;
        this.night = night;
        line.setStyle(Paint.Style.STROKE);
        line.setStrokeWidth(2);
        line.setColor(night ? 0x33FFFFFF : 0x22000000);
        text.setColor(night ? 0xCCFFFFFF : 0xCC000000);
        text.setTextSize(26);
        text.setTextAlign(Paint.Align.CENTER);
        small.setColor(night ? 0x99FFFFFF : 0x99000000);
        small.setTextSize(20);
        small.setTextAlign(Paint.Align.CENTER);
    }

    @Override protected void onMeasure(int wSpec, int hSpec) {
        int w = MeasureSpec.getSize(wSpec);
        if (MeasureSpec.getMode(wSpec) == MeasureSpec.UNSPECIFIED) w = 960;
        setMeasuredDimension(w, Math.max(1, Math.round(w * H / (float) W)));
    }

    private void box(Canvas c, float l, float t, float r, float b, String label) {
        RectF rc = new RectF(l, t, r, b);
        fill.setColor(night ? 0x16FFFFFF : 0x0D000000);
        c.drawRoundRect(rc, 14, 14, fill);
        c.drawRoundRect(rc, 14, 14, line);
        c.drawText(label, (l + r) / 2, (t + b) / 2 + 9, text);
    }

    private void bar(Canvas c, float x, String label) {
        RectF rc = new RectF(x, 130, x + 26, 590);
        fill.setColor(night ? 0x22FFFFFF : 0x14000000);
        c.drawRoundRect(rc, 12, 12, fill);
        c.drawRoundRect(rc, 12, 12, line);
        c.save();
        c.rotate(-90, x + 13, 360);
        c.drawText(label, x + 13, 360, small);
        c.restore();
    }

    private String bottomText() {
        if (p.bottomItems == null) return "";
        StringBuilder b = new StringBuilder();
        for (String k : p.bottomItems) {
            String n = null;
            if ("odo".equals(k)) n = "总里程";
            else if ("tripKm".equals(k)) n = "启动后里程";
            else if ("tripMin".equals(k)) n = "启动后时间";
            else if ("tripAvg".equals(k)) n = "平均车速";
            else if ("tripKwh".equals(k)) n = "平均能耗";
            else if ("soc".equals(k)) n = "电量";
            else if ("range".equals(k)) n = "续航";
            else if ("outside".equals(k)) n = "车外温度";
            if (n == null) continue;
            if (b.length() > 0) b.append("   ");
            b.append(n);
        }
        return b.toString();
    }

    @Override protected void onDraw(Canvas c) {
        float s = getWidth() / (float) W;
        c.save();
        c.scale(s, s);

        fill.setColor(night ? 0xFF0E0F13 : 0xFFF2F5F8);
        c.drawRect(0, 0, W, H, fill);
        c.drawRoundRect(new RectF(3, 3, W - 3, H - 3), 20, 20, line);

        // 车模：取仪表端的驻车矩形 carPark(850,130,1070,590)
        RectF car = new RectF(850, 130, 1070, 590);
        fill.setColor(night ? 0x18FFFFFF : 0x10000000);
        c.drawRoundRect(car, 56, 56, fill);
        c.drawRoundRect(car, 56, 56, line);
        c.drawText("车模 / SR", 960, 360, text);

        // 胎压：四轮数值紧贴车模左右（layoutWheels：xL=824 右对齐 / xR=1096 左对齐，
        // 前轴 y=240、后轴 y=489），不是屏幕四角。
        if (p.tpmsP || p.tpmsD) {
            small.setTextAlign(Paint.Align.RIGHT);
            c.drawText("2.4", 812, 246, small);
            c.drawText("2.4", 812, 495, small);
            small.setTextAlign(Paint.Align.LEFT);
            c.drawText("2.4", 1108, 246, small);
            c.drawText("2.4", 1108, 495, small);
            small.setTextAlign(Paint.Align.CENTER);
        }

        if (p.lyric && !p.lyricCard && !p.lyricBottom) box(c, 0, 0, 640, 186, "歌词");
        if (p.nav) box(c, 1311, 553, 1614, 625, "导航卡");
        if (p.lyricCard) {
            float l = p.lyricLeft ? 110 : 1310;
            box(c, l, 450, l + 490, 670, "音乐卡");
        }
        if (p.lyricBottom) box(c, 520, 470, 1400, 600, "歌词（底部）");

        if (p.alt) bar(c, p.altLeft ? 18 : 1876, "海拔");
        if (p.pwrBar) bar(c, p.pwrRight ? 1876 : 18, "功率");

        if (p.bsd) {
            line.setColor(night ? 0x662ED3A3 : 0x6620A070);
            c.drawArc(new RectF(700, 220, 900, 460), 110, 70, false, line);
            c.drawArc(new RectF(1020, 220, 1220, 460), 0, 70, false, line);
            line.setColor(night ? 0x33FFFFFF : 0x22000000);
        }

        // 左下电瓶/车内、底部数据行（voltX=430 / tripBottom=708）
        if (p.volt) box(c, 380, 660, 560, 718, "电压/车内");
        String bottom = bottomText();
        if (bottom.length() > 0) {
            small.setTextAlign(Paint.Align.CENTER);
            c.drawText(bottom, 960, 706, small);
        }

        small.setTextAlign(Paint.Align.RIGHT);
        c.drawText("布局示意 · 非实车截图", 1900, 36, small);
        small.setTextAlign(Paint.Align.CENTER);

        c.restore();
    }
}
