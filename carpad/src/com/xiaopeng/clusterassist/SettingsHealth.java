package com.xiaopeng.clusterassist;

import android.os.SystemClock;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Locale;

final class SettingsHealth {
    static final String HTTP="HTTP", IC="仪表", PROBE="代理";
    private static final long SEND_FRESH_MS=15000;
    private static String target="", transport="";
    private static long sent=-1;
    private static final ArrayDeque<Event> history = new ArrayDeque<>();
    private static final class Event {
        final String source, title;
        final long time;
        Event(String s,String t) { source=s; title=t; time=System.currentTimeMillis(); }
    }
    private SettingsHealth() { }

    static synchronized void transport(String host,String mode) {
        if (!target.equals(host)) { target=host; sent=-1; transport=""; }
        if (!mode.equals(transport)) add(HTTP, "HTTP".equals(mode) ? "仪表确认收到数据" :
            "FTP".equals(mode) ? "已通过 FTP 发送" : "发送失败");
        transport=mode;
        sent=SystemClock.elapsedRealtime();
    }

    static synchronized String sending(String host,boolean enabled) {
        if (!enabled) return "已暂停";
        if (!target.equals(host) || sent < 0 || SystemClock.elapsedRealtime()-sent > SEND_FRESH_MS)
            return "等待发送确认";
        if ("HTTP".equals(transport)) return "正常 · 仪表已确认收包";
        if ("FTP".equals(transport)) return "已回退 FTP";
        return "发送失败 · 检查连接";
    }

    private static String lastReturn="", lastProbe="";
    static synchronized String[] read(Prefs p) {
        boolean enabled=p.master && p.bridge;
        String h=sending(p.host,enabled);
        long age=IcLink.statusAgeMs();
        boolean returned=enabled && age>=0 && IcLink.statusJson()!=null;
        String ret=!enabled?"已暂停":returned? "最近状态 · " + elapsed(age) :
            IcLink.isUp() ? "等待新状态" : "未收到状态 · 检查连接";
        boolean probe=enabled && CarProbe.fresh();
        String pro=!enabled?"已暂停":probe?"正常 · 已收到快照":
            "暂无新快照 · 检查授权";
        if (enabled) {
            String retKey=returned?"已收到新状态":"暂无新状态";
            String probeKey=probe?"已收到代理快照":"暂无新快照，检查车机授权";
            if (!retKey.equals(lastReturn)) add(IC,retKey);
            if (!probeKey.equals(lastProbe)) add(PROBE,probeKey);
            lastReturn=retKey; lastProbe=probeKey;
        } else { lastReturn=""; lastProbe=""; }
        return new String[]{h,ret,pro};
    }
    private static String elapsed(long age) { return age<1000?"刚刚":(age/1000)+" 秒前"; }
    private static void add(String s,String t) {
        history.addFirst(new Event(s,t));
        if(history.size()>30) history.removeLast();
    }
    static synchronized String summary(String filter) {
        ArrayList<String> a=new ArrayList<>();
        java.text.SimpleDateFormat fmt=new java.text.SimpleDateFormat("HH:mm:ss",Locale.ROOT);
        for(Event e:history) {
            if (!"全部".equals(filter) && !e.source.equals(filter)) continue;
            a.add(fmt.format(new java.util.Date(e.time))+"  "+e.source+" · "+e.title);
            if(a.size()==8) break;
        }
        return a.isEmpty()?"暂无可归类的事件；原始日志仍可查看。":android.text.TextUtils.join("\n",a);
    }
}
