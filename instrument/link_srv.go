package main

// 车机 ↔ 仪表 运行态长连接（HTTP，默认 :9003）。
//
// 为什么走 HTTP：Issue #9 已实车验证「车机能主动向仪表建立 HTTP 长连接」，
// 并明确不再把自定义 TCP/TLV 往返当作前置条件。这里只做首批切流：
//
//	POST /v1/ext     车机推完整 ext 快照（字段与 ext.json 相同），仪表只放内存
//	GET  /v1/status  流式回推状态（NDJSON，2 秒一行；连接存活 = 车机在线）
//
// 并发约定：
//   - ext 与状态都在 mu 下交接，渲染主循环只做一次内存拷贝 + json.Marshal；
//   - 状态帧走深度 1 的通道 + 非阻塞投递：对端不读只会丢帧，绝不阻塞 20fps 渲染；
//   - 单客户端：新状态流顶掉旧流，避免车机重启后旧连接吊着不放、status.json 一直不落盘。
//
// 监听无鉴权，与 FTP（root/空密码）、30510、9002 同处一个信任域，只影响显示数据。

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	// linkMaxExt ext 快照上限：正常 2~4KB，留足余量但不接受任意大包
	linkMaxExt = 64 << 10
	// linkStatusQ 状态投递队列深度：只保最新一帧
	linkStatusQ = 1
	// linkConnIdle 连接空闲超时；流式响应本身不受影响
	linkConnIdle = 90 * time.Second
	// linkReplayFresh 新状态流接入时回放最近一帧的时限。
	// 太旧的帧带的是旧挡位/旧开关，宁可让车机等下一拍，也不要让它当成"当前状态"。
	linkReplayFresh = 5 * time.Second
)

// linkStream 是一条在线的状态流（一个 HTTP 长响应）。
type linkStream struct {
	ch   chan []byte
	done chan struct{}
}

// link 是 daemon 起的那一个长连接服务实例（未启用/没起来时为 nil）。
var link *linkSrv

// linkExtSource 取长连接里的 ext 快照；没有实例或还没收到过数据时 ok=false。
// 时效判断交给调用方：watchExt 用"收到时刻 + ext.ttlMs"，和文件 mtime 同一套规则。
func linkExtSource() (ExtData, time.Time, uint64, bool) {
	if link == nil {
		return ExtData{}, time.Time{}, 0, false
	}
	return link.extSnapshot()
}

// linkSrv 是对外监听的那一个实例；daemon 里用包级 link 变量引用。
type linkSrv struct {
	port int
	logf func(string, ...any)

	mu     sync.Mutex
	ext    ExtData
	extAt  time.Time
	extSeq uint64
	last   []byte
	lastAt time.Time
	stream *linkStream

	srv *http.Server
	ln  net.Listener
}

func newLinkSrv(port int, logf func(string, ...any)) *linkSrv {
	if port < 0 || port > 65535 {
		port = 9003
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &linkSrv{port: port, logf: logf}
}

// start 起监听；失败返回错误，由调用方决定是否重试（端口被占等）。
func (l *linkSrv) start() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/ext", l.handleExt)
	mux.HandleFunc("/v1/status", l.handleStatus)
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(l.port))
	if err != nil {
		return err
	}
	l.ln = ln
	// 不设 WriteTimeout：状态流是一条长响应，写超时会把正常的长连接掐断。
	l.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       linkConnIdle,
	}
	go func() {
		if err := l.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			l.logf("长连接: HTTP 服务退出 %v", err)
		}
	}()
	return nil
}

func (l *linkSrv) stop() {
	if l.srv != nil {
		_ = l.srv.Close()
	}
}

// addr 返回实际监听地址（测试用 :0 时只有这样才能拿到真实端口）。
func (l *linkSrv) addr() string {
	if l.ln == nil {
		return ""
	}
	return l.ln.Addr().String()
}

// online 是否已有车机在位（状态流存在）。
func (l *linkSrv) online() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.stream != nil
}

// extSnapshot 取最近一次车机推来的 ext 与接收时刻。
// 有效性（TTL）由调用方按时刻判断，这里不做时效裁剪。
func (l *linkSrv) extSnapshot() (ExtData, time.Time, uint64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.ext, l.extAt, l.extSeq, l.extSeq > 0
}

// publishStatus 把一帧状态交给在线的状态流；没有车机在位时返回 false，
// 调用方据此决定是否落盘 status.json。
//
// 注意：这里只做非阻塞投递，写 socket 完全在 HTTP handler 的 goroutine 里，
// 渲染主循环（20fps）不会被对端拖住。
func (l *linkSrv) publishStatus(doc statusDoc) bool {
	b, err := json.Marshal(doc)
	if err != nil {
		return false
	}
	now := time.Now()
	l.mu.Lock()
	l.last, l.lastAt = b, now
	s := l.stream
	l.mu.Unlock()
	if s == nil {
		return false
	}
	select {
	case s.ch <- b:
	default: // 队列已满：丢掉旧帧再放新的，保证车机看到的是最新状态
		select {
		case <-s.ch:
		default:
		}
		select {
		case s.ch <- b:
		default:
		}
	}
	return true
}

// handleExt 接收车机推来的完整 ext 快照。
//
// 只解析、只入内存：不落盘、不回写 ext.json。字段语义与 loadExt 完全一致，
// 所以 watchExt 可以把它当成"另一路数据源"处理。
func (l *linkSrv) handleExt(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, linkMaxExt+1))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}
	if len(body) > linkMaxExt {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	var e ExtData
	if err := json.Unmarshal(body, &e); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	l.mu.Lock()
	l.ext, l.extAt, l.extSeq = e, time.Now(), l.extSeq+1
	l.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// handleStatus 建立仪表 → 车机的状态流。
//
// 一行一帧 NDJSON：车机按行切分，读到哪一帧就把哪一帧当"最新状态"。
// 连接本身即在线信号：断开后 daemon 下一拍就会恢复写 status.json。
func (l *linkSrv) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/x-ndjson")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")

	s := &linkStream{ch: make(chan []byte, linkStatusQ), done: make(chan struct{})}
	l.mu.Lock()
	old := l.stream
	l.stream = s
	last := l.last
	lastAt := l.lastAt
	l.mu.Unlock()
	if old != nil {
		close(old.done) // 单客户端：新流顶掉旧流
		l.logf("长连接: 新车机状态流接入，旧流被顶替")
	} else {
		l.logf("长连接: 车机状态流已接入")
	}
	defer func() {
		if l.detach(s) {
			l.logf("长连接: 车机状态流断开")
		}
	}()

	w.WriteHeader(http.StatusOK)
	fl.Flush()
	if len(last) > 0 && time.Since(lastAt) <= linkReplayFresh {
		if err := writeStatusLine(w, last); err != nil {
			return
		}
		fl.Flush()
	}
	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.done:
			return
		case b := <-s.ch:
			if err := writeStatusLine(w, b); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// detach 清掉流归属；返回它是否仍是当前流（被顶替的旧流不重复打日志）。
func (l *linkSrv) detach(s *linkStream) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stream == s {
		l.stream = nil
		return true
	}
	return false
}

func writeStatusLine(w io.Writer, b []byte) error {
	if _, err := w.Write(b); err != nil {
		return err
	}
	_, err := w.Write([]byte{'\n'})
	return err
}
