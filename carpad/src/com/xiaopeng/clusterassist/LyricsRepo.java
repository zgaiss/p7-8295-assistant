package com.xiaopeng.clusterassist;

import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.net.URLEncoder;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * 歌词备用源 B：主通道 XUI 与 MediaSession 都拿不到 LRC 时，按「歌名 + 歌手」联网去网易云搜一份。
 *
 * 流程（还原自萌宠 App v3.0.18 LyricsRepo）：
 *   1. 关键词清洗：去掉 (Live)/(伴奏)/(Remix)/(feat. xx)/(电影版) 这类括号后缀，去掉 " - 副标题"
 *   2. 搜索：music.163.com/api/search/get/web?type=1&limit=8（浏览器 UA + Referer + appver=2.9.7）
 *   3. 打分：歌手命中 +3、歌名命中 +3；命中 伴奏/纯音乐/cover/原唱/remix/翻唱 -5
 *   4. 按分数从高到低最多试 5 首取 /api/song/lyric?id=…&lv=1&kv=1&tv=-1，解析出非空时间轴就收工
 *   5. 成功存内存缓存；失败的记时间戳 30 秒内不重试；BUSY 集合防同一首歌并发重复请求
 */
public final class LyricsRepo {

    private static final String TAG = "P7LyricsRepo";

    private static final long RETRY_MS = 30000;
    private static final int MAX_TRY = 5;
    private static final String UA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 "
            + "(KHTML, like Gecko) Chrome/120.0 Safari/537.36";
    private static final Pattern P_TIME = Pattern.compile("\\[\\d{1,3}:\\d{1,2}");
    private static final String[] BAD_WORDS = {"伴奏", "纯音乐", "cover", "原唱", "remix", "翻唱"};

    /** 成功缓存：key=歌名|歌手 → LRC 原文 */
    private static final Map<String, String> READY = new HashMap<>();
    /** 失败退避：key → 失败时刻 */
    private static final Map<String, Long> FAIL = new HashMap<>();
    /** 正在请求中的 key */
    private static final Set<String> BUSY = new HashSet<>();

    private LyricsRepo() {
    }

    /** 已缓存的 LRC 原文；没有返回 null */
    public static String cached(String title, String artist) {
        String k = key(title, artist);
        if (k.isEmpty()) return null;
        synchronized (READY) {
            return READY.get(k);
        }
    }

    /** 发起后台联网找词；已有缓存 / 正在找 / 30 秒内失败过 → 直接返回不发请求 */
    public static void request(final String title, final String artist) {
        final String k = key(title, artist);
        if (k.isEmpty()) return;
        synchronized (READY) {
            if (READY.containsKey(k)) return;
            if (BUSY.contains(k)) return;
            Long f = FAIL.get(k);
            if (f != null && System.currentTimeMillis() - f < RETRY_MS) return;
            BUSY.add(k);
        }
        Thread th = new Thread(new Runnable() {
            @Override public void run() {
                String lrc = null;
                try {
                    lrc = fetchOnce(title, artist);
                } catch (Throwable t) {
                    Log.w(TAG, "找词异常: " + t);
                }
                synchronized (READY) {
                    BUSY.remove(k);
                    if (lrc != null && !lrc.isEmpty()) {
                        READY.put(k, lrc);
                        FAIL.remove(k);
                        Log.i(TAG, "找词成功 key=" + k + " len=" + lrc.length());
                    } else {
                        FAIL.put(k, System.currentTimeMillis());
                        Log.i(TAG, "找词失败 key=" + k);
                    }
                }
            }
        }, "lyrics-repo");
        th.setDaemon(true);
        th.start();
    }

    private static String key(String title, String artist) {
        String t = title == null ? "" : title.trim();
        String a = artist == null ? "" : artist.trim();
        if (t.isEmpty()) return "";
        return t + "|" + a;
    }

    /** 关键词清洗：去掉 " - 副标题" 与括号后缀 */
    static String cleanKeyword(String s) {
        if (s == null) return "";
        String t = s;
        int dash = t.indexOf(" - ");
        if (dash > 0) t = t.substring(0, dash);
        t = t.replaceAll("(?i)[\\s]*[（(\\[【][^）)\\]】]*[）)\\]】]", "");
        return t.trim();
    }

    private static final class Cand {
        final long id;
        final String name;
        final String artists;
        final int score;
        Cand(long id, String name, String artists, int score) {
            this.id = id; this.name = name; this.artists = artists; this.score = score;
        }
    }

    private static String fetchOnce(String title, String artist) throws Exception {
        String kwTitle = cleanKeyword(title);
        String kwArtist = cleanKeyword(artist);
        String q = (kwTitle + " " + kwArtist).trim();
        if (q.isEmpty()) return null;
        String body = httpGet("https://music.163.com/api/search/get/web?csrf_token=&s="
                + URLEncoder.encode(q, "UTF-8") + "&type=1&offset=0&total=true&limit=8");
        if (body == null) return null;
        JSONObject o = new JSONObject(body);
        JSONObject result = o.optJSONObject("result");
        JSONArray songs = result == null ? null : result.optJSONArray("songs");
        if (songs == null || songs.length() == 0) return null;

        String tL = kwTitle.toLowerCase(Locale.ROOT);
        String aL = kwArtist.toLowerCase(Locale.ROOT);
        List<Cand> cands = new ArrayList<>();
        for (int i = 0; i < songs.length(); i++) {
            JSONObject so = songs.optJSONObject(i);
            if (so == null) continue;
            long id = so.optLong("id", 0);
            if (id <= 0) continue;
            String nm = so.optString("name", "");
            String ar = "";
            JSONArray aa = so.optJSONArray("artists");
            if (aa != null) {
                for (int j = 0; j < aa.length(); j++) {
                    JSONObject a = aa.optJSONObject(j);
                    if (a == null) continue;
                    if (!ar.isEmpty()) ar += "/";
                    ar += a.optString("name", "");
                }
            }
            int sc = 0;
            String nmL = nm.toLowerCase(Locale.ROOT);
            if (!tL.isEmpty() && (nmL.contains(tL) || tL.contains(nmL))) sc += 3;
            String arL = ar.toLowerCase(Locale.ROOT);
            if (!aL.isEmpty() && (arL.contains(aL) || aL.contains(arL))) sc += 3;
            String all = (nm + " " + ar).toLowerCase(Locale.ROOT);
            for (String w : BAD_WORDS) {
                if (all.contains(w)) { sc -= 5; break; }
            }
            cands.add(new Cand(id, nm, ar, sc));
        }
        if (cands.isEmpty()) return null;
        Collections.sort(cands, new Comparator<Cand>() {
            @Override public int compare(Cand x, Cand y) {
                return Integer.compare(y.score, x.score);
            }
        });
        int tries = Math.min(MAX_TRY, cands.size());
        for (int i = 0; i < tries; i++) {
            Cand c = cands.get(i);
            String jb = httpGet("https://music.163.com/api/song/lyric?id=" + c.id + "&lv=1&kv=1&tv=-1");
            if (jb == null) continue;
            try {
                JSONObject jo = new JSONObject(jb);
                JSONObject lrcObj = jo.optJSONObject("lrc");
                String lrc = lrcObj == null ? "" : lrcObj.optString("lyric", "");
                if (hasTimeline(lrc)) {
                    Log.i(TAG, "命中 id=" + c.id + " " + c.name + " - " + c.artists + " score=" + c.score);
                    return lrc;
                }
            } catch (Throwable ignored) {
            }
        }
        return null;
    }

    private static boolean hasTimeline(String lrc) {
        return lrc != null && !lrc.isEmpty() && P_TIME.matcher(lrc).find();
    }

    private static String httpGet(String urlStr) {
        HttpURLConnection conn = null;
        try {
            URL url = new URL(urlStr);
            conn = (HttpURLConnection) url.openConnection();
            conn.setConnectTimeout(5000);
            conn.setReadTimeout(6000);
            conn.setRequestMethod("GET");
            conn.setRequestProperty("User-Agent", UA);
            conn.setRequestProperty("Referer", "https://music.163.com/");
            conn.setRequestProperty("Cookie", "appver=2.9.7");
            int code = conn.getResponseCode();
            if (code != 200) return null;
            InputStream in = conn.getInputStream();
            ByteArrayOutputStream bos = new ByteArrayOutputStream();
            byte[] buf = new byte[4096];
            int n;
            while ((n = in.read(buf)) > 0) {
                bos.write(buf, 0, n);
                if (bos.size() > 512 * 1024) break; // 歌词/搜索结果不可能这么大，防异常响应
            }
            in.close();
            return new String(bos.toByteArray(), "UTF-8");
        } catch (Throwable t) {
            Log.w(TAG, "httpGet 失败: " + t + " " + urlStr);
            return null;
        } finally {
            if (conn != null) conn.disconnect();
        }
    }
}
