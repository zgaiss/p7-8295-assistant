package com.xiaopeng.clusterassist;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Path;
import android.view.View;

final class CarNavIcon extends View {
    private final int kind;
    private final Paint p=new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Path path=new Path();
    CarNavIcon(Context c,int k){super(c);kind=k;setImportantForAccessibility(IMPORTANT_FOR_ACCESSIBILITY_NO);}
    void tint(int color){p.setColor(color);invalidate();}
    @Override protected void onDraw(Canvas c){
        c.save();c.scale(getWidth()/28f,getHeight()/28f);
        p.setStyle(Paint.Style.STROKE);p.setStrokeWidth(1.9f);p.setStrokeCap(Paint.Cap.ROUND);
        p.setStrokeJoin(Paint.Join.ROUND);path.reset();
        if(kind==0){
            c.drawArc(4,5,24,25,162,216,false,p);
            c.drawLine(14,15,19,10,p); p.setStyle(Paint.Style.FILL);c.drawCircle(14,15,1.7f,p);
            c.drawLine(9,22,19,22,p);
        }else if(kind==1){
            path.moveTo(16,3);path.lineTo(7,15);path.lineTo(13,15);path.lineTo(12,25);
            path.lineTo(22,12);path.lineTo(15,12);path.close();c.drawPath(path,p);
        }else{
            c.drawLine(5,7,23,7,p);c.drawLine(5,14,23,14,p);c.drawLine(5,21,23,21,p);
        }
        c.restore();
    }
}
