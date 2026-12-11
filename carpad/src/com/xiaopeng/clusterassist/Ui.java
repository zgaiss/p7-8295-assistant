package com.xiaopeng.clusterassist;

import android.content.Context;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.widget.LinearLayout;
import android.widget.TextView;

/** Shared native settings UI with semantic day/night tokens. */
public class Ui {
    // 大屏设置使用正常 dp；行高、按钮触控面积单独控制。
    public static final float FS = 1.5f;    // 全局字号 +50%（实车 2400×1200 上 1.0/1.25 都偏小）
    public static final float SCALE = 1.0f;

    public final Context c;
    public final Typeface bold;
    public final Typeface xpFont;   // 阿里巴巴普惠体（对齐原版）；加载失败为 null
    public final boolean night;
    final CarStyle style;
    android.app.Dialog activeDialog;

    public final int bgRoot, bgMain, bgNavSel, textTitle, textNav, textSub, textGrp,
            textChip, textSubtle, textVer, status, tagGreen, tagWarn, tagRed,
            btnDarkText, sep, btnGreen, btnDark, inputBg, inputStroke, logBg,
            btnPriText, stepperBg, stepperSym, chipOff;

    public Ui(Context c) {
        this.c = c;
        // 和推给仪表的 night 字段走同一套判断。只看 Configuration.uiMode 在这台
        // 车机上不跟随：切昼夜不总发标准配置变更，界面会停在启动时的配色。
        night = NightMode.effectiveNight(c);
        style = new CarStyle(night);
        bgRoot = style.page; bgMain = style.page; bgNavSel = style.selected;
        textTitle = style.ink; textNav = style.ink; textSub = style.muted;
        textGrp = style.muted; textChip = style.actionInk; textSubtle = style.muted;
        textVer = style.muted; status = style.warn;
        tagGreen = style.actionInk; tagWarn = style.warn; tagRed = style.danger;
        btnDarkText = style.ink; sep = style.rule;
        btnGreen = style.selected; btnDark = style.control; inputBg = style.control;
        inputStroke = style.rule; logBg = style.control; btnPriText = style.actionInk;
        stepperBg = style.control; stepperSym = style.ink; chipOff = style.control;
        // 对齐原版：界面字体统一用阿里巴巴普惠体（完整字体，8.6MB）
        Typeface xf = null;
        try {
            xf = Typeface.createFromAsset(c.getAssets(), "Alibaba-PuHuiTi-Regular.ttf");
        } catch (Throwable ignored) {
        }
        xpFont = xf;
        bold = Typeface.create(xf != null ? xf : Typeface.DEFAULT, Typeface.BOLD);
    }

    public int dp(float v) {
        return Math.round(TypedValue.applyDimension(TypedValue.COMPLEX_UNIT_DIP, v,
                c.getResources().getDisplayMetrics()) * SCALE);
    }

    public TextView t(String s, float sp, int color) {
        TextView v = new TextView(c);
        v.setText(s);
        v.setTextSize(sp * FS * SCALE);
        v.setTextColor(color);
        return v;
    }

    TextView role(String label, int sp, int color, boolean emphasis) {
        TextView v=t(label,sp,color);
        if(emphasis) v.setTypeface(bold);
        else if(xpFont!=null) v.setTypeface(xpFont);
        return v;
    }

    CarDialog dialog() { return new CarDialog(this); }

    public GradientDrawable round(int color, float radiusDp) {
        GradientDrawable g = new GradientDrawable();
        g.setColor(color);
        g.setCornerRadius(dp(radiusDp));
        return g;
    }

    public GradientDrawable stroke(int fill, int strokeColor, float radiusDp, float wDp) {
        GradientDrawable g = new GradientDrawable();
        g.setColor(fill);
        g.setStroke(dp(wDp), strokeColor);
        g.setCornerRadius(dp(radiusDp));
        return g;
    }

    /** 面板顶部标题行：20sp 粗体 + 状态 chip（11sp，淡绿底） */
    public LinearLayout pageHeader(String title, TextView chip) {
        LinearLayout r = new LinearLayout(c);
        r.setOrientation(LinearLayout.HORIZONTAL);
        r.setGravity(Gravity.CENTER_VERTICAL);
        TextView t1 = t(title, CarStyle.TITLE, textTitle);
        t1.setTypeface(bold);
        r.addView(t1);
        if (chip != null) {
            LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            lp.leftMargin = dp(12);
            r.addView(chip, lp);
        }
        return r;
    }

    public TextView chip(String s) {
        TextView v = t(s, CarStyle.CAPTION, textChip);
        v.setBackground(round(style.tint, 9));
        v.setPadding(dp(10), dp(4), dp(10), dp(4));
        return v;
    }

    static final class Section { final String name; Section(String n) { name=n; } }

    /** 区域标签：10sp 灰字，例如「中央车模 · 驻车/行驶」 */
    public TextView group(String s) {
        TextView v = t(s, 14, textGrp);
        v.setTypeface(bold);
        v.setTag(new Section(s));
        v.setPadding(0, dp(18), 0, dp(4));
        return v;
    }

    public View sep() {
        View v = new View(c);
        v.setTag(Boolean.FALSE);
        v.setBackgroundColor(sep);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, dp(1));
        lp.topMargin = dp(14);
        v.setLayoutParams(lp);
        return v;
    }

    /** 开关项：开关在左，右侧「标题 + 标签」与 13sp 说明 */
    public LinearLayout toggleItem(String title, String tag, String desc, boolean checked,
                                   PillSwitch.OnChange onChange) {
        LinearLayout row = new LinearLayout(c);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(dp(CarStyle.BUTTON));
        row.setPadding(0, dp(8), 0, dp(8));

        PillSwitch sw = new PillSwitch(c);
        sw.setCheckedSilently(checked);
        sw.setOnChange(onChange);
        LinearLayout.LayoutParams slp = new LinearLayout.LayoutParams(dp(54), dp(CarStyle.TARGET));
        slp.leftMargin = dp(12);
        sw.setContentDescription(title);

        LinearLayout col = new LinearLayout(c);
        col.setOrientation(LinearLayout.VERTICAL);
        LinearLayout head = new LinearLayout(c);
        head.setOrientation(LinearLayout.HORIZONTAL);
        head.setGravity(Gravity.CENTER_VERTICAL);
        head.addView(t(title, CarStyle.BODY, textTitle));
        if (tag != null && !tag.isEmpty()) {
            TextView tg = t(tag, CarStyle.CAPTION, textChip);
            tg.setBackground(round(style.tint, 9));
            tg.setPadding(dp(7), dp(2), dp(7), dp(2));
            LinearLayout.LayoutParams tlp = new LinearLayout.LayoutParams(
                    ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT);
            tlp.leftMargin = dp(8);
            head.addView(tg, tlp);
        }
        col.addView(head);
        if (desc != null && !desc.isEmpty()) {
            TextView d = t(desc, CarStyle.CAPTION, textSub);
            d.setPadding(0, dp(4), 0, 0);
            col.addView(d);
        }
        row.addView(col, new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        row.addView(sw, slp);
        row.setTag(sw);
        return row;
    }

    /** 步进器项：左侧标签，右侧 [− 数值 +] 圆角块 */
    public LinearLayout stepperItem(String label, String value,
                                    View.OnClickListener minus, View.OnClickListener plus) {
        LinearLayout row = new LinearLayout(c);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setPadding(0, dp(8), 0, dp(8));
        row.addView(t(label, CarStyle.BODY, textTitle),
                new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        LinearLayout box = new LinearLayout(c);
        box.setOrientation(LinearLayout.HORIZONTAL);
        box.setGravity(Gravity.CENTER_VERTICAL);
        box.setBackground(round(stepperBg, 10));

        TextView m = t("−", 22, stepperSym);
        m.setGravity(Gravity.CENTER);
        m.setOnClickListener(minus);
        box.addView(m, new LinearLayout.LayoutParams(dp(52), dp(CarStyle.TARGET)));

        TextView v = t(value, 15, textTitle);
        v.setTypeface(bold);
        v.setGravity(Gravity.CENTER);
        v.setSingleLine(true);
        box.addView(v, new LinearLayout.LayoutParams(dp(86), dp(CarStyle.TARGET)));

        TextView p = t("+", 22, stepperSym);
        p.setGravity(Gravity.CENTER);
        p.setOnClickListener(plus);
        box.addView(p, new LinearLayout.LayoutParams(dp(52), dp(CarStyle.TARGET)));

        row.addView(box);
        row.setTag(v);
        return row;
    }

    /** 常规按钮和弹窗确认分属不同视觉角色。 */
    public TextView button(String label, boolean primary, View.OnClickListener l) {
        TextView b = t(label, CarStyle.BUTTON_TEXT, primary ? btnPriText : btnDarkText);
        b.setTypeface(bold);
        b.setGravity(Gravity.CENTER);
        b.setBackground(round(primary ? btnGreen : btnDark, 12));
        b.setOnClickListener(l);
        b.setMinHeight(dp(CarStyle.TARGET));
        b.setClickable(true);
        b.setFocusable(true);
        return b;
    }

    /** 一行等宽常规动作。 */
    public LinearLayout buttonRow(View... buttons) {
        LinearLayout row = new LinearLayout(c);
        row.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.topMargin = dp(12);
        row.setLayoutParams(lp);
        for (int i = 0; i < buttons.length; i++) {
            LinearLayout.LayoutParams blp = new LinearLayout.LayoutParams(0, dp(CarStyle.BUTTON), 1f);
            if (i > 0) blp.leftMargin = dp(10);
            row.addView(buttons[i], blp);
        }
        return row;
    }

    public android.widget.EditText input(String value, int inputType, int widthDp) {
        android.widget.EditText e = new android.widget.EditText(c);
        e.setText(value);
        e.setTextSize(CarStyle.BODY * FS * SCALE);
        e.setTextColor(textTitle);
        e.setInputType(inputType);
        e.setSingleLine(true);
        e.setBackground(stroke(inputBg, inputStroke, 10, 1));
        e.setPadding(dp(16), 0, dp(16), 0);
        e.setLayoutParams(new LinearLayout.LayoutParams(
                widthDp <= 0 ? ViewGroup.LayoutParams.MATCH_PARENT : dp(widthDp), dp(CarStyle.TARGET)));
        return e;
    }

    /** 两列并排（原版里成对出现的开关就是这样摆的） */
    public LinearLayout pair(View left, View right) {
        LinearLayout row = new LinearLayout(c);
        row.setOrientation(LinearLayout.HORIZONTAL);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        row.addView(left, lp);
        LinearLayout.LayoutParams rp = new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f);
        rp.leftMargin = dp(28);
        if (right != null) row.addView(right, rp);
        return row;
    }

    public TextView hint(String s) {
        TextView v = t(s, CarStyle.CAPTION, textSubtle);
        v.setPadding(0, dp(8), 0, 0);
        return v;
    }

    public TextView note(String s) {
        TextView v = t(s, CarStyle.BODY, textSub);
        v.setLineSpacing(dp(4), 1f);
        return v;
    }
}
