package com.xiaopeng.clusterassist;

import android.app.Dialog;
import android.content.DialogInterface;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.RippleDrawable;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

/** One visual template; callers retain their original labels, actions and cancelability. */
final class CarDialog {
    private final Ui ui;
    private String title="", message="";
    private final String[] labels=new String[3];
    private final DialogInterface.OnClickListener[] clicks=new DialogInterface.OnClickListener[3];
    private boolean cancelable=true;
    CarDialog(Ui ui) { this.ui=ui; }
    CarDialog setTitle(String s) { title=s; return this; }
    CarDialog setMessage(String s) { message=s; return this; }
    CarDialog setCancelable(boolean v) { cancelable=v; return this; }
    CarDialog setNegativeButton(String label, DialogInterface.OnClickListener l) { labels[0]=label; clicks[0]=l; return this; }
    CarDialog setNeutralButton(String label, DialogInterface.OnClickListener l) { labels[1]=label; clicks[1]=l; return this; }
    CarDialog setPositiveButton(String label, DialogInterface.OnClickListener l) { labels[2]=label; clicks[2]=l; return this; }

    Dialog show() {
        final CarStyle s=ui.style;
        final Dialog dialog=new Dialog(ui.c);
        if(ui.activeDialog!=null)ui.activeDialog.dismiss();
        ui.activeDialog=dialog;
        dialog.setOnDismissListener(new DialogInterface.OnDismissListener(){
            @Override public void onDismiss(DialogInterface closed){if(ui.activeDialog==closed)ui.activeDialog=null;}
        });
        dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);
        dialog.setCancelable(cancelable);
        // System AlertDialog default: outside dismissal follows cancelability.
        dialog.setCanceledOnTouchOutside(cancelable);
        final int usable=ui.c.getResources().getDisplayMetrics().widthPixels;
        final int width=Math.min(ui.dp(690),Math.max(ui.dp(260),usable-ui.dp(36)));
        final int p=width<ui.dp(510)?ui.dp(20):ui.dp(CarStyle.DIALOG_X);
        int height=ui.c.getResources().getDisplayMetrics().heightPixels;
        if(ui.c instanceof android.app.Activity){
            android.graphics.Rect frame=new android.graphics.Rect();
            ((android.app.Activity)ui.c).getWindow().getDecorView().getWindowVisibleDisplayFrame(frame);
            if(frame.height()>0)height=Math.min(height,frame.height());
        }
        int visible=0;for(String l:labels)if(l!=null)visible++;
        boolean stack=visible==3 && width<ui.dp(520);
        final boolean smallHeight=height<ui.dp(580);
        final int vertical=ui.dp(smallHeight?16:CarStyle.DIALOG_Y);
        LinearLayout body=new LinearLayout(ui.c);
        body.setOrientation(LinearLayout.VERTICAL);
        body.setPadding(p,vertical,p,vertical);
        body.setBackground(ui.round(s.dialog,CarStyle.DIALOG_RADIUS));
        TextView head=ui.role(title,CarStyle.SECTION,s.ink,true);
        head.setAccessibilityHeading(true); head.setGravity(Gravity.CENTER);
        body.addView(head,new LinearLayout.LayoutParams(-1,-2));
        ScrollView scroll=new ScrollView(ui.c);
        TextView copy=ui.role(message,CarStyle.BODY,s.ink,false);
        copy.setGravity(message.indexOf('\n')<0 ? Gravity.CENTER : Gravity.START);
        copy.setLineSpacing(ui.dp(4),1f);
        scroll.addView(copy,new ScrollView.LayoutParams(-1,-2));
        float textWidth=width-2*p;
        android.text.StaticLayout measure=android.text.StaticLayout.Builder.obtain(message,0,message.length(),copy.getPaint(),Math.max(1,(int)textWidth))
            .setLineSpacing(ui.dp(4),1f).build();
        LinearLayout.LayoutParams center=new LinearLayout.LayoutParams(-1,
            Math.min(measure.getHeight()+ui.dp(5),Math.max(ui.dp(72),height-ui.dp((smallHeight?171:213)+(stack?124:0)))));
        center.topMargin=ui.dp(16);
        body.addView(scroll,center);
        LinearLayout actions=new LinearLayout(ui.c);
        actions.setOrientation(stack?LinearLayout.VERTICAL:LinearLayout.HORIZONTAL);
        int[] codes={DialogInterface.BUTTON_NEGATIVE,DialogInterface.BUTTON_NEUTRAL,DialogInterface.BUTTON_POSITIVE};
        for(int i=0;i<3;i++) {
            if(labels[i]==null) continue;
            final int index=i;
            int fill=i==2?s.confirm:s.cancel;
            TextView button=ui.role(labels[i],CarStyle.BUTTON_TEXT,i==2?s.confirmInk:s.ink,true);
            button.setGravity(Gravity.CENTER);
            button.setMinHeight(ui.dp(CarStyle.DIALOG_BUTTON));
            button.setPadding(ui.dp(8),0,ui.dp(8),0);
            button.setBackground(new RippleDrawable(ColorStateList.valueOf(0x18000000),ui.round(fill,13),null));
            button.setFocusable(true);
            button.setOnClickListener(new View.OnClickListener(){ public void onClick(View v){ if(clicks[index]!=null)clicks[index].onClick(dialog,codes[index]); dialog.dismiss(); }});
            LinearLayout.LayoutParams lp=stack?new LinearLayout.LayoutParams(-1,-2):new LinearLayout.LayoutParams(0,-2,1f);
            if(actions.getChildCount()>0) { if(stack)lp.topMargin=ui.dp(6); else lp.leftMargin=ui.dp(12); }
            actions.addView(button,lp);
        }
        LinearLayout.LayoutParams bottom=new LinearLayout.LayoutParams(-1,-2);
        bottom.topMargin=ui.dp(smallHeight?12:24);
        body.addView(actions,bottom);
        dialog.setContentView(body,new ViewGroup.LayoutParams(-1,-2));
        Window window=dialog.getWindow();
        if(window!=null){window.setBackgroundDrawable(new ColorDrawable(Color.TRANSPARENT));window.setDimAmount(s.night?.58f:.36f);}
        dialog.show();
        if(window!=null) window.setLayout(width,-2);
        return dialog;
    }
}
