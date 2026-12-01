package com.xiaopeng.clusterassist;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;
import com.sun.net.httpserver.HttpServer;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.nio.charset.Charset;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.atomic.AtomicInteger;

/**
 * IcLink 的主机测试：只验证 HTTP 协议交互与重连策略。
 *
 * 不含 Android、真实仪表或 FB 链路；仪表端对应实现见 instrument/link_srv.go
 * （那边的 Go 单测覆盖服务端一侧）。
 */
public final class LinkTest {
    private static final Charset UTF8 = Charset.forName("UTF-8");

    public static void main(String[] args) throws Exception {
        Fake fake = new Fake();
        try {
            IcLink.stop();
            IcLink.start("127.0.0.1", fake.port());

            waitFor("状态流接入", 8000, new Cond() {
                @Override public boolean ok() {
                    return IcLink.isUp();
                }
            });
            check(fake.statusConns.get() == 1, "状态流连接数 = " + fake.statusConns.get() + "，期望 1");
            waitFor("收到状态帧", 4000, new Cond() {
                @Override public boolean ok() {
                    return IcLink.statusJson() != null;
                }
            });
            String st = IcLink.statusJson();
            check(st != null && st.contains("\"mode\":\"park\""), "状态内容不对: " + st);
            check(IcLink.statusAgeMs() >= 0, "状态年龄应可读: " + IcLink.statusAgeMs());

            check(IcLink.pushExt("{\"volt\":12.4,\"bsd\":[0,1]}"), "长连接在线时 pushExt 应成功");
            waitFor("ext 到达仪表", 4000, new Cond() {
                @Override public boolean ok() {
                    return fake.lastExt != null;
                }
            });
            check("{\"volt\":12.4,\"bsd\":[0,1]}".equals(fake.lastExt),
                    "仪表收到的 ext 被改动了: " + fake.lastExt);

            // 断流：仪表侧结束响应 → 车机必须自己发现并重连，而不是永久半死
            fake.dropFirst = true;
            waitFor("断流后 isUp=false", 8000, new Cond() {
                @Override public boolean ok() {
                    return !IcLink.isUp();
                }
            });
            waitFor("自动重连", 15000, new Cond() {
                @Override public boolean ok() {
                    return IcLink.isUp() && fake.statusConns.get() >= 2;
                }
            });
            check(IcLink.pushExt("{\"volt\":12.5}"), "重连后 pushExt 应恢复");

            // 主动停掉：不再持有连接，也不再拿旧状态糊弄调用方
            IcLink.stop();
            check(!IcLink.isUp(), "stop 后 isUp 应为 false");
            check(IcLink.statusJson() == null, "stop 后不应再返回旧状态");
            check(!IcLink.pushExt("{}"), "stop 后 pushExt 应返回 false");
        } finally {
            IcLink.stop();
            fake.stop();
        }
        System.out.println("LinkTest OK");
    }

    private interface Cond {
        boolean ok();
    }

    private static void waitFor(String what, long timeoutMs, Cond cond) throws Exception {
        long end = System.currentTimeMillis() + timeoutMs;
        while (System.currentTimeMillis() < end) {
            if (cond.ok()) return;
            Thread.sleep(20);
        }
        throw new AssertionError("等超时：" + what);
    }

    private static void check(boolean ok, String msg) {
        if (!ok) throw new AssertionError(msg);
    }

    /** 假仪表：/v1/status 长响应 + /v1/ext 收包。 */
    private static final class Fake implements HttpHandler {
        private final HttpServer srv;
        private final ExecutorService pool;
        final AtomicInteger statusConns = new AtomicInteger();
        volatile String lastExt;
        volatile boolean dropFirst;
        volatile boolean closing;

        Fake() throws IOException {
            srv = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
            pool = Executors.newCachedThreadPool(new ThreadFactory() {
                @Override public Thread newThread(Runnable r) {
                    Thread t = new Thread(r, "p7-link-test");
                    t.setDaemon(true);
                    return t;
                }
            });
            srv.setExecutor(pool);
            srv.createContext("/", this);
            srv.start();
        }

        int port() {
            return srv.getAddress().getPort();
        }

        void stop() {
            closing = true;
            srv.stop(0);
            pool.shutdownNow();
        }

        @Override
        public void handle(HttpExchange ex) throws IOException {
            String path = ex.getRequestURI().getPath();
            if ("/v1/status".equals(path)) {
                status(ex);
            } else if ("/v1/ext".equals(path)) {
                ext(ex);
            } else {
                ex.sendResponseHeaders(404, -1);
                ex.close();
            }
        }

        private void status(HttpExchange ex) throws IOException {
            final int conn = statusConns.incrementAndGet();
            ex.getResponseHeaders().set("Content-Type", "application/x-ndjson");
            ex.sendResponseHeaders(200, 0); // 0 = chunked，一直写到连接结束
            OutputStream out = ex.getResponseBody();
            int tick = 0;
            try {
                while (!closing) {
                    if (dropFirst && conn == 1 && tick >= 1) return; // 模拟仪表结束这条流
                    tick++;
                    out.write(("{\"tick\":" + tick + ",\"mode\":\"park\"}\n").getBytes(UTF8));
                    out.flush();
                    Thread.sleep(120);
                }
            } catch (IOException ignored) {
                // 对端关了，正常
            } catch (InterruptedException ignored) {
                Thread.currentThread().interrupt();
            } finally {
                try {
                    out.close();
                } catch (Throwable ignored) {
                }
                ex.close();
            }
        }

        private void ext(HttpExchange ex) throws IOException {
            if (!"POST".equalsIgnoreCase(ex.getRequestMethod())) {
                ex.sendResponseHeaders(405, -1);
                ex.close();
                return;
            }
            InputStream in = ex.getRequestBody();
            ByteArrayOutputStream b = new ByteArrayOutputStream();
            byte[] buf = new byte[4096];
            int n;
            while ((n = in.read(buf)) > 0) b.write(buf, 0, n);
            in.close();
            lastExt = new String(b.toByteArray(), UTF8);
            ex.sendResponseHeaders(204, -1); // 204：没有响应体
            ex.close();
        }
    }
}
