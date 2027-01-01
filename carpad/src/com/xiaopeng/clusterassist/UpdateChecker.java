package com.xiaopeng.clusterassist;

import android.content.Context;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.URL;

/**
 * 在线更新：从 GitHub Releases 检查新版本、下载 APK 并校验。
 *
 * 约定：每个正式版本打 tag v&lt;versionName&gt;，Release 上传资产 P7仪表助手-&lt;versionName&gt;.apk。
 * 检查 GET /repos/{repo}/releases?per_page=10，按时间倒序找第一个带 .apk 资产的 Release
 * （没有 APK 的旧 Release 如 v2.19.5 会被跳过）；下载后校验包名 / 版本号 / 签名再交给安装器。
 */
public final class UpdateChecker {

    private static final String TAG = "P7Update";
    public static final String REPO = "zgaiss/p7-8295-assistant";
    public static final String PKG = "com.xiaopeng.clusterassist";
    private static final String API =
            "https://api.github.com/repos/" + REPO + "/releases?per_page=10";
    private static final String UA = "P7-Assistant-Updater/1.0";

    private UpdateChecker() {
    }

    /** 一个可用的 Release（带 APK 资产） */
    public static final class Release {
        public String tag = "";        // v2.25.12
        public String version = "";    // 2.25.12（去掉 v）
        public String notes = "";      // Release 正文
        public String apkName = "";
        public String apkUrl = "";
        public long apkSize = -1;
    }

    public interface CheckCb {
        /** 成功 r != null；没有带 APK 的 Release 时 r == null 且 err 说明原因；请求失败 err 非空 */
        void onCheck(Release r, String err);
    }

    public interface DlCb {
        void onProgress(long done, long total);
        void onDone(File apk, String err);
    }

    /** 当前安装的版本名（Manifest versionName） */
    public static String currentVersion(Context ctx) {
        try {
            PackageInfo pi = ctx.getPackageManager().getPackageInfo(ctx.getPackageName(), 0);
            return pi.versionName == null ? "" : pi.versionName;
        } catch (Throwable t) {
            return "";
        }
    }

    /** 点分版本号比较：a 比 b 新返回正数，相同 0，旧返回负数 */
    public static int compareVersion(String a, String b) {
        String[] x = (a == null ? "" : a.replaceFirst("^[vV]", "")).split("\\D+");
        String[] y = (b == null ? "" : b.replaceFirst("^[vV]", "")).split("\\D+");
        int n = Math.max(x.length, y.length);
        for (int i = 0; i < n; i++) {
            int xi = 0, yi = 0;
            try {
                if (i < x.length && !x[i].isEmpty()) xi = Integer.parseInt(x[i]);
            } catch (Throwable ignored) {
            }
            try {
                if (i < y.length && !y[i].isEmpty()) yi = Integer.parseInt(y[i]);
            } catch (Throwable ignored) {
            }
            if (xi != yi) return xi > yi ? 1 : -1;
        }
        return 0;
    }

    /** 检查 GitHub 最新带 APK 的 Release（后台线程；回调在主线程） */
    public static void check(final CheckCb cb) {
        final Handler h = new Handler(Looper.getMainLooper());
        new Thread(new Runnable() {
            @Override public void run() {
                Release out = null;
                String err = null;
                try {
                    String body = httpGetString(API);
                    JSONArray arr = new JSONArray(body);
                    for (int i = 0; i < arr.length(); i++) {
                        JSONObject r = arr.optJSONObject(i);
                        if (r == null) continue;
                        JSONArray assets = r.optJSONArray("assets");
                        if (assets == null) continue;
                        String apkName = null, apkUrl = null;
                        long size = -1;
                        for (int j = 0; j < assets.length(); j++) {
                            JSONObject a = assets.optJSONObject(j);
                            if (a == null) continue;
                            String nm = a.optString("name", "");
                            if (!nm.toLowerCase().endsWith(".apk")) continue;
                            apkName = nm;
                            apkUrl = a.optString("browser_download_url", "");
                            size = a.optLong("size", -1);
                            break;
                        }
                        if (apkUrl == null || apkUrl.isEmpty()) continue; // 这个 Release 没带 APK，跳过
                        Release rel = new Release();
                        rel.tag = r.optString("tag_name", "");
                        rel.version = rel.tag.replaceFirst("^[vV]", "");
                        rel.notes = r.optString("body", "");
                        rel.apkName = apkName;
                        rel.apkUrl = apkUrl;
                        rel.apkSize = size;
                        out = rel;
                        break;
                    }
                    if (out == null) err = "GitHub 上没有找到带 APK 的 Release（发布须按约定上传 P7仪表助手-<版本>.apk，详见 AGENTS.md 第 13 节）";
                } catch (Throwable t) {
                    err = shortErr("检查失败", t);
                    Log.w(TAG, err);
                }
                final Release fout = out;
                final String ferr = err;
                h.post(new Runnable() {
                    @Override public void run() {
                        cb.onCheck(fout, ferr);
                    }
                });
            }
        }, "p7-upd-check").start();
    }

    /** 下载目录（App 私有）：files/update */
    public static File updateDir(Context ctx) {
        File d = new File(ctx.getFilesDir(), "update");
        if (!d.exists()) d.mkdirs();
        return d;
    }

    /** 下载后的 APK 文件名（纯 ASCII，避免 URI 编码问题） */
    public static String apkFileName(Release r) {
        return "P7A_" + r.version.replaceAll("[^0-9A-Za-z]", "_") + ".apk";
    }

    /** 下载 Release 的 APK 到 files/update/，完成后校验大小；回调在工作线程（MainActivity 自行 post 主线程） */
    public static void download(final Context ctx, final Release r, final DlCb cb) {
        new Thread(new Runnable() {
            @Override public void run() {
                File dir = updateDir(ctx);
                File part = new File(dir, apkFileName(r) + ".part");
                File out = new File(dir, apkFileName(r));
                try {
                    if (out.exists()) out.delete();
                    if (part.exists()) part.delete();
                    long got = downloadTo(r.apkUrl, part, cb);
                    if (r.apkSize > 0 && got != r.apkSize) {
                        throw new IOException("大小不符：" + got + " / " + r.apkSize);
                    }
                    if (!part.renameTo(out)) throw new IOException("重命名失败");
                    cb.onDone(out, null);
                } catch (Throwable t) {
                    try {
                        part.delete();
                    } catch (Throwable ignored) {
                    }
                    cb.onDone(null, shortErr("下载失败", t));
                }
            }
        }, "p7-upd-dl").start();
    }

    private static long downloadTo(String urlStr, File part, DlCb cb) throws Exception {
        HttpURLConnection conn = null;
        String cur = urlStr;
        for (int hop = 0; hop < 5; hop++) {
            URL u = new URL(cur);
            conn = (HttpURLConnection) u.openConnection();
            conn.setConnectTimeout(8000);
            conn.setReadTimeout(15000);
            conn.setInstanceFollowRedirects(false);
            conn.setRequestProperty("User-Agent", UA);
            int code = conn.getResponseCode();
            if (code == 301 || code == 302 || code == 303 || code == 307 || code == 308) {
                String loc = conn.getHeaderField("Location");
                conn.disconnect();
                if (loc == null) throw new IOException("重定向缺少 Location");
                cur = loc;
                continue;
            }
            if (code != 200) throw new IOException("HTTP " + code);
            break;
        }
        if (conn == null) throw new IOException("重定向次数过多");
        long total = conn.getContentLength();
        long done = 0;
        long lastPost = 0;
        InputStream in = null;
        FileOutputStream fos = null;
        try {
            in = conn.getInputStream();
            fos = new FileOutputStream(part);
            byte[] buf = new byte[16384];
            int n;
            while ((n = in.read(buf)) > 0) {
                fos.write(buf, 0, n);
                done += n;
                long now = System.currentTimeMillis();
                if (now - lastPost > 200) {
                    lastPost = now;
                    cb.onProgress(done, total);
                }
            }
            fos.flush();
        } finally {
            try {
                if (fos != null) fos.close();
            } catch (Throwable ignored) {
            }
            try {
                if (in != null) in.close();
            } catch (Throwable ignored) {
            }
            try {
                conn.disconnect();
            } catch (Throwable ignored) {
            }
        }
        cb.onProgress(done, total > 0 ? total : done);
        return done;
    }

    /**
     * 安装前校验：包名一致、versionCode 高于当前、签名与当前一致。
     * 通过返回 null，否则返回可读的错误原因。
     */
    public static String verifyApk(Context ctx, File apk) {
        try {
            PackageManager pm = ctx.getPackageManager();
            PackageInfo cur = pm.getPackageInfo(ctx.getPackageName(), 0);
            PackageInfo info = pm.getPackageArchiveInfo(apk.getAbsolutePath(), PackageManager.GET_SIGNATURES);
            if (info == null) return "安装包解析失败";
            if (!PKG.equals(info.packageName)) return "包名不匹配：" + info.packageName;
            if (info.versionCode <= cur.versionCode) {
                return "版本不高于当前（" + info.versionCode + " ≤ " + cur.versionCode + "）";
            }
            Signature[] a = cur.signatures;
            Signature[] b = info.signatures;
            if (a == null || b == null || a.length == 0 || b.length == 0) return "缺少签名信息";
            if (!sameBytes(a[0].toByteArray(), b[0].toByteArray())) return "签名与当前版本不一致";
            return null;
        } catch (Throwable t) {
            return "校验异常：" + t;
        }
    }

    private static boolean sameBytes(byte[] a, byte[] b) {
        if (a == null || b == null || a.length != b.length) return false;
        for (int i = 0; i < a.length; i++) if (a[i] != b[i]) return false;
        return true;
    }

    private static String httpGetString(String urlStr) throws Exception {
        HttpURLConnection conn = null;
        try {
            URL u = new URL(urlStr);
            conn = (HttpURLConnection) u.openConnection();
            conn.setConnectTimeout(8000);
            conn.setReadTimeout(10000);
            conn.setRequestProperty("User-Agent", UA);
            conn.setRequestProperty("Accept", "application/vnd.github+json");
            int code = conn.getResponseCode();
            if (code != 200) throw new IOException("HTTP " + code);
            BufferedReader br = new BufferedReader(new InputStreamReader(conn.getInputStream(), "UTF-8"));
            StringBuilder sb = new StringBuilder();
            char[] buf = new char[4096];
            int n;
            while ((n = br.read(buf)) > 0) sb.append(buf, 0, n);
            br.close();
            return sb.toString();
        } finally {
            if (conn != null) conn.disconnect();
        }
    }

    private static String shortErr(String what, Throwable t) {
        String msg = t == null ? "" : String.valueOf(t.getMessage());
        if (msg == null || msg.isEmpty()) msg = String.valueOf(t);
        if (msg.length() > 120) msg = msg.substring(0, 120);
        return what + "：" + msg;
    }
}
