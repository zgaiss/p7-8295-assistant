package com.xiaopeng.clusterassist;

import android.animation.ValueAnimator;
import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.view.View;
import android.view.animation.DecelerateInterpolator;

/**
 * 胶囊开关，尺寸与配色照原版 PillToggle：轨道 48×22dp、圆点 16dp、边距 3dp；
 * 开：#0DCA85（夜 #089969），关：#CDD4DD（夜 #31333A）。
 */
public class PillSwitch extends View {

    public interface OnChange {
        void onChanged(PillSwitch sw, boolean checked);
    }

    private final Paint track = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint dot = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final RectF rect = new RectF();
    private boolean checked;
    private float anim;
    private ValueAnimator animator;
    private OnChange listener;
    private final CarStyle style;
    private final android.animation.ArgbEvaluator colors=new android.animation.ArgbEvaluator();
    private final float dpi;

    public PillSwitch(Context c) {
        super(c);
        style = new CarStyle(NightMode.isNight(c));
        dpi = c.getResources().getDisplayMetrics().density;
        dot.setColor(0xFFFFFFFF);
        setClickable(true);
    }

    public boolean isChecked() { return checked; }

    public void setChecked(boolean v) {
        if (checked == v) return;
        checked = v;
        animateTo(v);
        if (listener != null) listener.onChanged(this, v);
    }

    /**
     * 静默设置状态，不触发 onChanged。
     *
     * 必须 cancel 正在跑的动画：用户点了一下（setChecked 已启动 140ms 滑动），
     * 回调里判定"不能打开"再调本方法复位时，若不停动画，下一帧的
     * onAnimationUpdate 会把 anim 又推到 1，开关视觉上自己滑回"开"——
     * 表现就是"上限 4 个，界面上却有 5 个亮着"（2026-12-09 车主反馈）。
     */
    public void setCheckedSilently(boolean v) {
        if (animator != null) animator.cancel();
        checked = v;
        anim = v ? 1f : 0f;
        invalidate();
    }

    public void setOnChange(OnChange l) { listener = l; }

    @Override public boolean performClick() {
        setChecked(!checked);
        return super.performClick();
    }

    private void animateTo(boolean v) {
        float to = v ? 1f : 0f;
        if (animator != null) animator.cancel();
        if(!ValueAnimator.areAnimatorsEnabled()){anim=to;invalidate();return;}
        animator = ValueAnimator.ofFloat(anim, to);
        animator.setDuration(220);
        animator.setInterpolator(new DecelerateInterpolator());
        animator.addUpdateListener(new ValueAnimator.AnimatorUpdateListener() {
            @Override public void onAnimationUpdate(ValueAnimator a) {
                anim = (Float) a.getAnimatedValue();
                invalidate();
            }
        });
        animator.start();
    }

    @Override protected void onDetachedFromWindow(){if(animator!=null)animator.cancel();anim=checked?1f:0f;super.onDetachedFromWindow();}

    @Override protected void onDraw(Canvas canvas) {
        float w=getWidth(), h=getHeight();
        float trackH=Math.min(h,27f*dpi);
        float r=trackH/2f, y=h/2f;
        rect.set(0,y-r,w,y+r);
        track.setColor((Integer)colors.evaluate(anim,style.trackOff,style.accent));
        canvas.drawRoundRect(rect,r,r,track);
        float d=Math.min(18f*dpi,trackH-4f*dpi);
        float margin=4f*dpi;
        float x = margin + anim * (w - margin * 2 - d);
        canvas.drawCircle(x + d / 2f, y, d / 2f, dot);
    }
}
