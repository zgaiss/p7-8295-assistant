package main

// 长连接（HTTP）的主机测试：只验证协议、内存交接与状态门控，
// 不涉及 fb1/DBus/车机实际链路（那些只能在实车验证）。

import (
	"bufio"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func startTestLink(t *testing.T) *linkSrv {
	t.Helper()
	l := newLinkSrv(0, nil) // :0 = 由内核挑端口，避免测试之间抢 9003
	if err := l.start(); err != nil {
		t.Fatalf("start link: %v", err)
	}
	t.Cleanup(l.stop)
	return l
}

func postExt(t *testing.T, l *linkSrv, body string) int {
	t.Helper()
	res, err := http.Post("http://"+l.addr()+"/v1/ext", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST /v1/ext: %v", err)
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等超时：%s", what)
}

// readLineWithin 在时限内读一行；超时返回 ok=false（后台读协程随测试进程结束）。
func readLineWithin(rd *bufio.Reader, d time.Duration) (string, bool) {
	type got struct {
		line string
		err  error
	}
	ch := make(chan got, 1)
	go func() {
		s, err := rd.ReadString('\n')
		ch <- got{s, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil && r.line == "" {
			return "", false
		}
		return strings.TrimSuffix(r.line, "\n"), true
	case <-time.After(d):
		return "", false
	}
}

func TestLinkExtSnapshot(t *testing.T) {
	l := startTestLink(t)
	if l.online() {
		t.Fatal("还没接入车机就报 online")
	}
	if _, _, _, ok := l.extSnapshot(); ok {
		t.Fatal("没收到 ext 就 have data")
	}
	if code := postExt(t, l, `{"ts":1,"volt":12.4,"night":1,"bsd":[0,1],`+
		`"lyric":{"cur":"第一行","next":"第二行"},"tpms":[2.41,2.42,2.43,2.44]}`); code != http.StatusNoContent {
		t.Fatalf("POST 返回 %d，期望 204", code)
	}
	ext, at, seq, ok := l.extSnapshot()
	if !ok || seq != 1 {
		t.Fatalf("snapshot ok=%v seq=%d", ok, seq)
	}
	if ext.Volt == nil || *ext.Volt != 12.4 || ext.Night == nil || *ext.Night != 1 {
		t.Fatalf("字段没解出来: %+v", ext)
	}
	if len(ext.BSD) != 2 || ext.BSD[1] != 1 {
		t.Fatalf("盲区没解出来: %+v", ext.BSD)
	}
	if ext.Lyric == nil || ext.Lyric.Cur != "第一行" || ext.Lyric.Next != "第二行" {
		t.Fatalf("歌词没解出来: %+v", ext.Lyric)
	}
	if len(ext.TPMS) != 4 || ext.TPMS[3] != 2.44 {
		t.Fatalf("胎压没解出来: %+v", ext.TPMS)
	}
	if age := time.Since(at); age < 0 || age > 2*time.Second {
		t.Fatalf("接收时刻不对: %v", age)
	}
	// 第二帧：序号必须递增，watchExt 靠它判断"有没有新数据"
	if code := postExt(t, l, `{"volt":12.5}`); code != http.StatusNoContent {
		t.Fatalf("第二帧返回 %d", code)
	}
	if _, _, seq2, _ := l.extSnapshot(); seq2 != 2 {
		t.Fatalf("序号没递增: %d", seq2)
	}
}

func TestLinkExtRejects(t *testing.T) {
	l := startTestLink(t)
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"半截 JSON", `{"volt":`, http.StatusBadRequest},
		{"数组不是对象", `[]`, http.StatusBadRequest},
		{"空 body", ``, http.StatusBadRequest},
		{"超限", `{"lyric":{"cur":"` + strings.Repeat("x", linkMaxExt) + `"}}`, http.StatusRequestEntityTooLarge},
	} {
		if code := postExt(t, l, tc.body); code != tc.want {
			t.Fatalf("%s: 返回 %d，期望 %d", tc.name, code, tc.want)
		}
	}
	res, err := http.Get("http://" + l.addr() + "/v1/ext")
	if err != nil {
		t.Fatalf("GET /v1/ext: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /v1/ext 返回 %d，期望 405", res.StatusCode)
	}
	if _, _, seq, ok := l.extSnapshot(); ok || seq != 0 {
		t.Fatalf("被拒绝的请求改了内存: ok=%v seq=%d", ok, seq)
	}
}

func TestLinkStatusStream(t *testing.T) {
	l := startTestLink(t)
	// 没有车机在位时：publishStatus 必须报 false（调用方据此落盘 status.json），
	// 但最后一帧要记住，供下次接入时回放。
	if l.publishStatus(statusDoc{Mode: "park", Version: "replay-me"}) {
		t.Fatal("没有状态流时 publishStatus 应返回 false")
	}
	req, _ := http.NewRequest(http.MethodGet, "http://"+l.addr()+"/v1/status", nil)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/status: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态流返回 %d", res.StatusCode)
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/x-ndjson" {
		t.Fatalf("Content-Type=%q", ct)
	}
	waitUntil(t, 2*time.Second, "online", l.online)
	rd := bufio.NewReader(res.Body)
	line, ok := readLineWithin(rd, 2*time.Second)
	if !ok || !strings.Contains(line, "replay-me") {
		t.Fatalf("接入时没有回放最近一帧: %q", line)
	}
	if !l.publishStatus(statusDoc{Mode: "drive", Version: "live"}) {
		t.Fatal("在线时 publishStatus 应返回 true")
	}
	line, ok = readLineWithin(rd, 2*time.Second)
	if !ok || !strings.Contains(line, `"mode":"drive"`) || !strings.Contains(line, `"version":"live"`) {
		t.Fatalf("状态帧内容不对: %q", line)
	}
	res.Body.Close()
	waitUntil(t, 2*time.Second, "断开后 online=false", func() bool { return !l.online() })
}

func TestLinkStatusSingleClient(t *testing.T) {
	l := startTestLink(t)
	first, err := http.Get("http://" + l.addr() + "/v1/status")
	if err != nil {
		t.Fatalf("first stream: %v", err)
	}
	defer first.Body.Close()
	waitUntil(t, 2*time.Second, "first online", l.online)
	rd := bufio.NewReader(first.Body)

	second, err := http.Get("http://" + l.addr() + "/v1/status")
	if err != nil {
		t.Fatalf("second stream: %v", err)
	}
	defer second.Body.Close()
	waitUntil(t, 2*time.Second, "second online", l.online)

	// 旧流必须被顶掉：读到 EOF（handler 返回，chunked 正常收尾），而不是一直挂着。
	// 只读一次：并发 ReadString 同一个 bufio.Reader 会打架。
	if _, ok := readLineWithin(rd, 3*time.Second); ok {
		t.Fatal("旧状态流没有被新流顶替")
	}
	second.Body.Close()
	waitUntil(t, 2*time.Second, "全部断开后 online=false", func() bool { return !l.online() })
}
