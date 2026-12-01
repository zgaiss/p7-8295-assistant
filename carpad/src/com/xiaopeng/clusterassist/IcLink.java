package com.xiaopeng.clusterassist;

import java.io.BufferedReader;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.Charset;

/**
 * 车机 → 仪表 运行态长连接（HTTP，默认 :9003）。
 *
 * <p>仪表端协议见 {@code instrument/link_srv.go}：</p>
 * <pre>
 *   POST /v1/ext     整车 ext 快照（字段同 ext.json）→ 204，仪表只放内存
 *   GET  /v1/status  流式回推状态（NDJSON，2 秒一行），连接存活即在位
 * </pre>
 *
 * <p>为什么要有这条连接：ext 原来每推一次就往 eMMC 写一个文件（.new + rename），
 * 歌词、盲区、红绿灯这类几 KB、只看"当前这一刻"的数据根本不需要落盘。走长连接后
 * 数据在仪表内存里交接；掉线时 {@link Deploy#pushExt} 自动退回原来的 FTP 文件通道。</p>
 *
 * <p>线程模型：只有一个守护线程维持状态流（断线从 2 秒起退避，最长 30 秒），
 * ext 的 POST 直接在调用方线程做（调用方本来就是后台线程，且 {@link Deploy#pushExt}
 * 已有串行锁）。所有方法都不抛异常：失败只返回 false 并记 {@link #lastError()}。</p>
 */
final class IcLink {
    /** 与仪表 config.json 的 link.port、README 的端口表一致 */
    static final int PORT = 9003;

    private static final int CONNECT_MS = 2000;
    /** 状态 2 秒一帧；读超时要留出几拍余量（仪表切 fb1/播放器时会有几秒卡顿） */
    private static final int READ_MS = 15000;
    private static final int RETRY_MS = 2000;
    /** 连不上时的退避上限：旧仪表根本没有 9003，不能每 2 秒白试一次 */
    private static final int RETRY_MAX_MS = 30000;
    /** 状态超过这个年龄就当没有（UI 继续走 FTP 兜底，不拿旧状态糊弄） */
    private static final int STATUS_FRESH_MS = 8000;
    private static final int EXT_MAX = 64 * 1024;
    private static final Charset UTF8 = Charset.forName("UTF-8");

    private static final Object LOCK = new Object();

    /** 会话代号：每次 start/stop 自增，旧线程看到代号变了就自行退出 */
    private static int gen;
    private static boolean running;
    private static String host = "";
    private static int port = PORT;
    private static Thread worker;
    private static HttpURLConnection stream;

    private static volatile boolean up;
    private static volatile String lastStatus;
    private static volatile long lastStatusNanos;
    private static volatile String lastError = "";

    private IcLink() {
    }

    /**
     * 确保有一条到 {@code h:p} 的状态流。同一目标重复调用是空操作；
     * 目标变了会先停掉旧流再重连。不会阻塞（只起线程）。
     */
    static void start(String h, int p) {
        if (h == null || h.length() == 0) return;
        if (p <= 0 || p > 65535) p = PORT;
        synchronized (LOCK) {
            if (running && h.equals(host) && p == port) return;
            stopLocked();
            host = h;
            port = p;
            running = true;
            lastStatus = null;
            lastStatusNanos = 0;
            final int g = ++gen;
            worker = new Thread(new Runnable() {
                @Override public void run() {
                    streamLoop(g);
                }
            }, "p7-link");
            worker.setDaemon(true);
            worker.start();
        }
    }

    static void stop() {
        synchronized (LOCK) {
            stopLocked();
        }
    }

    private static void stopLocked() {
        running = false;
        gen++;
        up = false;
        // 主动停掉就要把状态缓存一起清掉：调用方随后会走 FTP，不该再看到这条连接的旧数据
        lastStatus = null;
        lastStatusNanos = 0;
        if (stream != null) {
            try {
                stream.disconnect();
            } catch (Throwable ignored) {
            }
            stream = null;
        }
        if (worker != null) {
            worker.interrupt();
            worker = null;
        }
    }

    private static boolean alive(int g) {
        synchronized (LOCK) {
            return g == gen && running;
        }
    }

    static boolean isUp() {
        return up;
    }

    /** 最近一帧状态（原始 JSON），超过 {@link #STATUS_FRESH_MS} 或没收到过返回 null */
    static String statusJson() {
        String s = lastStatus;
        long at = lastStatusNanos;
        if (s == null || at == 0) return null;
        if ((System.nanoTime() - at) / 1000000L > STATUS_FRESH_MS) return null;
        return s;
    }

    static long statusAgeMs() {
        long at = lastStatusNanos;
        if (at == 0) return -1;
        return (System.nanoTime() - at) / 1000000L;
    }

    static String lastError() {
        return lastError;
    }

    /**
     * 把一份 ext 快照直接推给仪表内存。
     *
     * @return true = 长连接在线且仪表已收下（调用方不要再写 ext.json）；
     *         false = 没有连接或这次失败（调用方退回 FTP 文件通道）。
     */
    static boolean pushExt(String json) {
        if (json == null || !up) return false;
        String h;
        int p;
        synchronized (LOCK) {
            h = host;
            p = port;
        }
        if (h == null || h.length() == 0) return false;
        HttpURLConnection c = null;
        boolean ok = false;
        try {
            byte[] body = json.getBytes(UTF8);
            if (body.length > EXT_MAX) return false;
            c = (HttpURLConnection) url(h, p, "/v1/ext").openConnection();
            c.setConnectTimeout(CONNECT_MS);
            c.setReadTimeout(CONNECT_MS);
            c.setUseCaches(false);
            c.setDoOutput(true);
            c.setRequestMethod("POST");
            c.setRequestProperty("Content-Type", "application/json; charset=utf-8");
            c.setFixedLengthStreamingMode(body.length);
            OutputStream o = c.getOutputStream();
            o.write(body);
            o.flush();
            o.close();
            int code = c.getResponseCode();
            ok = code == 204 || code == 200 || code == 202;
            InputStream in = ok ? c.getInputStream() : c.getErrorStream();
            if (in != null) {
                try {
                    in.close();
                } catch (Throwable ignored) {
                }
            }
        } catch (Throwable t) {
            lastError = describe(t);
            ok = false;
        } finally {
            // 成功时不要 disconnect：让连接留在池里复用，别每次推送都重新握手。
            if (!ok && c != null) {
                try {
                    c.disconnect();
                } catch (Throwable ignored) {
                }
            }
        }
        return ok;
    }

    /** 状态流：连上就按行读，断了退避重连。整个生命周期只有一个线程。 */
    private static void streamLoop(int g) {
        int backoff = RETRY_MS;
        while (alive(g)) {
            boolean linked = false;
            HttpURLConnection c = null;
            try {
                String h;
                int p;
                synchronized (LOCK) {
                    h = host;
                    p = port;
                }
                c = (HttpURLConnection) url(h, p, "/v1/status").openConnection();
                c.setConnectTimeout(CONNECT_MS);
                c.setReadTimeout(READ_MS);
                c.setUseCaches(false);
                c.setInstanceFollowRedirects(false);
                c.setRequestProperty("Accept", "application/x-ndjson");
                int code = c.getResponseCode();
                if (code != 200) throw new java.io.IOException("HTTP " + code);
                synchronized (LOCK) {
                    if (g != gen || !running) {
                        return;
                    }
                    stream = c;
                    up = true;
                    lastError = "";
                    linked = true;
                }
                BufferedReader r = new BufferedReader(new InputStreamReader(c.getInputStream(), UTF8));
                String line;
                while (alive(g) && (line = r.readLine()) != null) {
                    line = line.trim();
                    if (line.length() < 2 || line.charAt(0) != '{') continue;
                    // 落缓存必须和 stop()/start() 互斥：否则一条刚停掉的流可以把
                    // 旧状态写回来，Deploy 就会拿它冒充当前仪表状态。
                    synchronized (LOCK) {
                        if (g != gen) return;
                        lastStatus = line;
                        lastStatusNanos = System.nanoTime();
                    }
                }
                lastError = "仪表关闭了状态流";
            } catch (Throwable t) {
                lastError = describe(t);
            } finally {
                synchronized (LOCK) {
                    if (stream == c) stream = null;
                    if (g == gen) up = false;
                }
                if (c != null) {
                    try {
                        c.disconnect();
                    } catch (Throwable ignored) {
                    }
                }
            }
            if (!alive(g)) return;
            if (linked) {
                backoff = RETRY_MS;
            } else {
                backoff = Math.min(backoff * 2, RETRY_MAX_MS);
            }
            try {
                Thread.sleep(backoff);
            } catch (InterruptedException e) {
                if (!alive(g)) return;
            }
        }
    }

    /** 拼出 http://host:port/path；用 URI 而不是已废弃的 URL 构造器（JDK 20+ 会告警） */
    private static URL url(String h, int p, String path) throws java.net.URISyntaxException, java.net.MalformedURLException {
        return new java.net.URI("http", null, h, p, path, null, null).toURL();
    }

    private static String describe(Throwable t) {
        String s = t.getClass().getSimpleName() + ": " + String.valueOf(t.getMessage());
        return s.length() > 160 ? s.substring(0, 160) : s;
    }
}
