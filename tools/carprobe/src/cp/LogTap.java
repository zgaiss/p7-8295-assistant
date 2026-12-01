package cp;

// 把只有 shell 才能读到的两类日志搬进代理，App 不再为它们起 adb shell：
//
//   tl  ：红绿灯领航的日志文件（/sdcard/Android/data/com.xiaopeng.light/cache/log/*.log）。
//         盯最新那个文件，按字节偏移只读新增内容；文件轮转或变短就把偏移归零。
//         只保留最后 TL_BYTES 字节，对应 App 原来 `tail -c 32768` 的口径。
//   nav ：常驻的 `logcat -v epoch -s NAV_XUINavigationInfoUpload NAV_BaseGuidePanel`。
//         子进程持续输出，这里读它的 stdout，保留最后 NAV_LINES 行。
//
// 两个线程都是 daemon；宿主（Agent）关闭时一起停。拿不到文件/进程时安静重试，
// 不打印、不抛异常——这是"尽力而为"的旁路，不能影响属性采集。

import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.RandomAccessFile;
import java.nio.charset.StandardCharsets;
import java.nio.file.DirectoryStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.ArrayDeque;
import java.util.Deque;

final class LogTap {
    static final String TL_DIR = "/sdcard/Android/data/com.xiaopeng.light/cache/log";
    static final String LOGCAT = "/system/bin/logcat";
    static final int TL_BYTES = 32768;
    static final int NAV_LINES = 400;
    static final int LINE_MAX = 4096;
    static final long TL_POLL_MS = 200;
    static final long NAV_RETRY_MS = 2000;

    private final Path dir;
    private final Object lock = new Object();
    private final byte[] tl = new byte[TL_BYTES];
    private int tlLen;
    private String tlFile = "";
    private long tlOffset;
    private final Deque<String> nav = new ArrayDeque<String>();

    private volatile boolean closed;
    private Process navProc;
    private Thread tlThread, navThread;

    LogTap(Path dir) {
        this.dir = dir;
    }

    void start() {
        tlThread = new Thread(new Runnable() {
            @Override public void run() {
                tlLoop();
            }
        }, "carprobe-logs-tl");
        tlThread.setDaemon(true);
        tlThread.start();
        navThread = new Thread(new Runnable() {
            @Override public void run() {
                navLoop();
            }
        }, "carprobe-logs-nav");
        navThread.setDaemon(true);
        navThread.start();
    }

    void close() {
        closed = true;
        Process p = navProc;
        if (p != null) {
            try {
                p.destroy();
            } catch (Throwable ignored) {
            }
        }
    }

    /** 红绿灯日志尾部（最多 TL_BYTES 字节） */
    String tlText() {
        synchronized (lock) {
            return new String(tl, 0, tlLen, StandardCharsets.UTF_8);
        }
    }

    /** 导航 logcat 尾部（最多 NAV_LINES 行） */
    String navText() {
        synchronized (lock) {
            StringBuilder b = new StringBuilder();
            for (String line : nav) b.append(line).append('\n');
            return b.toString();
        }
    }

    // ---------- 红绿灯：跟文件 ----------

    private void tlLoop() {
        while (!closed) {
            try {
                tlOnce();
            } catch (Throwable ignored) {
                // 日志被删/权限抖动都是常态，下一轮再看
            }
            sleep(TL_POLL_MS);
        }
    }

    private void tlOnce() throws IOException {
        Path newest = null;
        long newestAt = -1;
        if (Files.isDirectory(dir)) {
            DirectoryStream<Path> ds = Files.newDirectoryStream(dir, "*.log");
            try {
                for (Path p : ds) {
                    long at = Files.getLastModifiedTime(p).toMillis();
                    if (at >= newestAt) {
                        newestAt = at;
                        newest = p;
                    }
                }
            } finally {
                ds.close();
            }
        }
        if (newest == null) return;

        String name = newest.toString();
        long size = Files.size(newest);
        synchronized (lock) {
            if (!name.equals(tlFile) || size < tlOffset) { // 换文件 / 被截断
                tlFile = name;
                tlOffset = 0;
            }
        }
        if (size <= tlOffset) return;
        long want = Math.min(size - tlOffset, 256 * 1024);
        byte[] buf = new byte[(int) want];
        RandomAccessFile f = null;
        try {
            f = new RandomAccessFile(newest.toFile(), "r");
            f.seek(tlOffset);
            int n = f.read(buf);
            if (n <= 0) return;
            synchronized (lock) {
                appendTl(buf, n);
                tlOffset += n;
            }
        } finally {
            if (f != null) {
                try {
                    f.close();
                } catch (IOException ignored) {
                }
            }
        }
    }

    /** 追加到定长环形缓冲区，只留最后 TL_BYTES 字节 */
    private void appendTl(byte[] buf, int n) {
        if (n >= TL_BYTES) {
            System.arraycopy(buf, n - TL_BYTES, tl, 0, TL_BYTES);
            tlLen = TL_BYTES;
            return;
        }
        if (tlLen + n > TL_BYTES) {
            int drop = tlLen + n - TL_BYTES;
            System.arraycopy(tl, drop, tl, 0, tlLen - drop);
            tlLen -= drop;
        }
        System.arraycopy(buf, 0, tl, tlLen, n);
        tlLen += n;
    }

    // ---------- 导航：常驻 logcat ----------

    private void navLoop() {
        // 宿主测试环境没有 logcat/apex，直接不跑，免得每人开测试都刷一堆失败子进程
        if (!new File(LOGCAT).canExecute()) return;
        while (!closed) {
            Process p = null;
            try {
                p = new ProcessBuilder(LOGCAT, "-v", "epoch", "-s",
                        "NAV_XUINavigationInfoUpload", "NAV_BaseGuidePanel")
                        .redirectErrorStream(true).start();
                navProc = p;
                BufferedReader r = new BufferedReader(
                        new InputStreamReader(p.getInputStream(), StandardCharsets.UTF_8));
                String line;
                while (!closed && (line = r.readLine()) != null) {
                    if (line.length() > LINE_MAX) line = line.substring(0, LINE_MAX);
                    synchronized (lock) {
                        nav.addLast(line);
                        while (nav.size() > NAV_LINES) nav.removeFirst();
                    }
                }
            } catch (Throwable ignored) {
                // logcat 不在/权限不足/被杀：退避后重来
            } finally {
                navProc = null;
                if (p != null) {
                    try {
                        p.destroy();
                    } catch (Throwable ignored) {
                    }
                }
            }
            sleep(NAV_RETRY_MS);
        }
    }

    private void sleep(long ms) {
        try {
            Thread.sleep(ms);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            closed = true;
        }
    }
}
