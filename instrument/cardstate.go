package main

// 原厂左右卡片选择：仪表本机 getprop。
//
// 原厂 ECluster 的 loadCardSetting() 直接读这两个属性，切卡函数也会写回：
//
//	persist.hmi.left_card
//	persist.hmi.right_card
//
// 取值（card.kzb）：0=导航地图 1=音乐 2=车况 3=能耗 4=里程；
// 5 是渲染状态，不保证能手动选到，做摆位时按“未知/无卡”处理。
//
// 本文件只读，不写原厂设置；读不到/越界用 -1 表示未知，绝不按 0/1 猜。
// 另外“选中”不等于“可见”：Card.Visible 在 Kanzi 内，遮挡仍由弹窗事件处理
// （见 popup.go / paintFrame）；胎压报警灯暂不参与。

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	cardUnknown = -1
	cardNav     = 0
	cardMusic   = 1
	cardCar     = 2
	cardPower   = 3
	cardTrip    = 4
	cardSensor  = 5
)

// 原厂持久属性名：值由 /usr/bin/getprop 读取，文件事件由 cardwatch_linux.go 监听。
const (
	cardPropLeft  = "persist.hmi.left_card"
	cardPropRight = "persist.hmi.right_card"
)

var (
	// 变量而不是常量：主机单测可以临时指向假 getprop。
	cardPropPath    = "/usr/bin/getprop"
	cardPropTimeout = 500 * time.Millisecond
	// cardWake 只在切卡事件后叫醒读取循环；容量 1，连按多次只补读一次。
	cardWake = make(chan struct{}, 1)
)

// oemCards 最近一次读到的原厂左右卡选择；L/R=-1 表示该侧没读到。
type oemCards struct {
	L, R int
	At   time.Time
}

func (c oemCards) known() bool {
	// At 为零 = 还没读过；不能把零值当成「两侧都选了地图(0)」。
	return !c.At.IsZero() && c.L >= 0 && c.R >= 0
}

// raw 给 status.json 用：没读过时输出 -1，而不是零值 0/0。
func (c oemCards) raw() (int, int) {
	if c.At.IsZero() {
		return cardUnknown, cardUnknown
	}
	return c.L, c.R
}

// cardSide 某类卡在哪侧。只有恰好一侧是该类型才算选中；
// 两侧同类型时用配置侧做 tie-break；两侧都不是则 ok=false。
// 这里不再做“另一张卡对面”的推断：没选中就隐藏，避免切到车况/能耗时残留。
func (c oemCards) cardSide(typ int, tieLeft bool) (left bool, ok bool) {
	if !c.known() {
		return false, false
	}
	switch {
	case c.L == typ && c.R == typ:
		return tieLeft, true
	case c.L == typ:
		return true, true
	case c.R == typ:
		return false, true
	}
	return false, false
}

func (c oemCards) navSide(cfg Config) (left bool, ok bool) {
	return c.cardSide(cardNav, cfg.NavLeft)
}

func (c oemCards) musicSide(cfg Config) (left bool, ok bool) {
	return c.cardSide(cardMusic, cfg.lyricLeft())
}

// navSideLeft 助手导航卡实际侧别。只有原厂确实选中地图(0)时才返回 ok=true；
// 读不到、选中车况/能耗/里程、或两侧都不是地图时都不显示导航卡。
func navSideLeft(cfg Config, s snapshot) (left bool, ok bool) {
	return s.cards.navSide(cfg)
}

func navCardSelected(cfg Config, s snapshot) bool {
	_, ok := navSideLeft(cfg, s)
	return ok
}

func musicCardSelected(cfg Config, s snapshot) bool {
	_, ok := s.cards.musicSide(cfg)
	return ok
}

func (c oemCards) ageMs(now time.Time) int64 {
	if c.At.IsZero() {
		return -1
	}
	return now.Sub(c.At).Milliseconds()
}

// wakeCardRead 让读取循环尽快重读两侧。调用方包括 /data/property 文件事件、
// D-Bus 切卡键/菜单事件和 allcard 刷新；读取循环会立即读一次，再以 60ms 补读，
// 因为按键事件可能早于属性落盘。
func wakeCardRead() {
	// 记录切卡事件时刻：地图整块重绘在切卡后短时间让出原厂画面，等新卡状态落定。
	cardSwitchAt.Store(time.Now().UnixMilli())
	select {
	case cardWake <- struct{}{}:
	default: // 已经有一个待处理，合并
	}
}

// cardSwitchAt 最近一次切卡事件（含属性变化/切卡键/菜单/同步信号）的毫秒时刻。
// 地图重绘在切卡后 mapCardYieldMs 内让出原厂画面，避免「地图还盖着、原厂已换卡」的不同步。
var cardSwitchAt atomic.Int64

const mapCardYieldMs = 900

// cardYield 当前是否处于「切卡避让」窗口。
func cardYield(nowMs int64) bool {
	t := cardSwitchAt.Load()
	return t > 0 && nowMs-t >= 0 && nowMs-t < mapCardYieldMs
}

// cardBusyNow 主循环每轮写入：原厂切卡菜单开着/刚按切卡键（popupDetector.cardSwitchBusy）。
// paintFrame 画直通 UI 时用 cardBusy() 统一判断是否让出。
var cardBusyNow atomic.Bool

// cardBusy 是否要让出原厂画面：切卡事件窗口 或 原厂切卡菜单/按键窗口。
func cardBusy() bool {
	return cardBusyNow.Load() || cardYield(time.Now().UnixMilli())
}

// parseCardValue 解析 getprop 的单行输出。只接受 0..5；空值/异常/越界都算未知。
func parseCardValue(s string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || v < 0 || v > 5 {
		return cardUnknown, false
	}
	return v, true
}

func readCardProp(name string) (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), cardPropTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, cardPropPath, name).Output()
	if err != nil {
		return cardUnknown, false
	}
	return parseCardValue(string(out))
}

// setOEMCards 写入最近一次选择；读不到的一侧传 -1。
func (b *box) setOEMCards(l, r int) {
	b.mu.Lock()
	b.s.cards = oemCards{L: l, R: r, At: time.Now()}
	b.mu.Unlock()
}

// watchCards 启动先读一次；之后由属性文件 inotify、D-Bus 切卡事件和 1s 兜底共同驱动。
// getprop 是同步 fork/exec，放独立 goroutine，绝不阻塞渲染主循环。
func watchCards(b *box, lg *log.Logger, stop <-chan struct{}) {
	read := func() (int, int) {
		l, lok := readCardProp(cardPropLeft)
		r, rok := readCardProp(cardPropRight)
		if !lok {
			l = cardUnknown
		}
		if !rok {
			r = cardUnknown
		}
		b.setOEMCards(l, r)
		return l, r
	}
	last := ""
	logOnce := func(l, r int) {
		sig := fmt.Sprintf("%d/%d", l, r)
		if sig == last {
			return
		}
		last = sig
		lg.Printf("原厂卡片: 左=%s 右=%s @%s", cardName(l), cardName(r),
			time.Now().Format("15:04:05.000"))
	}

	l, r := read()
	logOnce(l, r)
	lastL, lastR := l, r

	// 属性文件事件是主路径；D-Bus 事件和 1s 轮询兜底（文件被替换/属性服务
	// 不走 /data/property 的固件）。
	stopWatch := watchCardProps(wakeCardRead)
	defer stopWatch()

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			l, r = read()
			logOnce(l, r)
			lastL, lastR = l, r
		case <-cardWake:
			// 事件可能早于属性落盘（切卡键按下时菜单还没选），先立刻读一次，
			// 再以 60ms 补读不超过 6 次；文件事件随后到会再触发一轮。
			for i := 0; i < 6; i++ {
				l, r = read()
				logOnce(l, r)
				if l != lastL || r != lastR {
					lastL, lastR = l, r
					break
				}
				select {
				case <-stop:
					return
				case <-time.After(60 * time.Millisecond):
				}
			}
		}
	}
}

func cardName(v int) string {
	switch v {
	case cardNav:
		return "地图(0)"
	case cardMusic:
		return "音乐(1)"
	case cardCar:
		return "车况(2)"
	case cardPower:
		return "能耗(3)"
	case cardTrip:
		return "里程(4)"
	case cardSensor:
		return "渲染态(5)"
	default:
		return "未知(-1)"
	}
}
