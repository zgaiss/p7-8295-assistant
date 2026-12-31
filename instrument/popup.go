package main

// 原厂弹窗避让：仪表本地状态机（不依赖 D-Bus，便于主机单测）。
//
// 数据来源与门控参数参考 P7ClusterAssist v1.2.294 的仪表 agent（p7agent.sh）：
//   host_icm_osdshow            音量/静音 OSD         → 右
//   host_icm_wheel_key          左 4 键 / 左右切卡键    → 左/右
//   host_icm_sync_signal        原厂切卡菜单开关        → 左/右
//   host_icm_bluetooth_phone    来电 status==1          → 右
//   host_egear_n_remind         N 档确认弹窗            → 左
//   host_bcm_door               四门数组任一非 0        → 左（P 档豁免）
//   host_vcu_current_gearlev    档位（R 档清窗 / P 档豁免）
//   host_eradar_display_state   车头雷达视图非 0        → 左（P 档豁免）
//   host_mcu_eautopilot_tips_id ACC tips 116/188        → 左
//   host_mcu_eacc_cc_light      ACC 灯 6→4 边沿         → 左 3.2s
//
// 关键设计：
//   - 只用仪表本地时钟。仪表 RTC 停在 2019，和车机差 8 小时，不能跨机比时间。
//   - 事件窗口只延长不缩短；窗口过期自动恢复（fail-open），不依赖车机推任何「结束」信号。
//   - 雷达/车门/N 档/菜单/来电是锁存量；bus 超过 5s 没有任何成功读数时清掉，
//     避免仪表 D-Bus 挂掉后卡片永久消失。
//   - R 档（nrem=0 且无开门）不隐藏任何卡；P 档不因开门/雷达隐藏。

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	popupKeyWindow  = 2500 * time.Millisecond // 左 4 键：ACC 3s / 空调 2s 折中
	popupOsdWindow  = 2500 * time.Millisecond // 音量/静音 OSD
	popupCardWindow = 1500 * time.Millisecond // 左/右切卡键
	popupCclWindow  = 3200 * time.Millisecond // ACC 激活灯 6→4 边沿
	popupTipsWindow = 6 * time.Second         // tips 116/188 防御上限（弹窗 3s 的两倍）
	popupBusStale   = 5 * time.Second         // 超过这个时间没有任何总线读数 → 清锁存
)

// popupGate 是某一帧的左右弹窗判定结果，供绘制与 status.json 使用。
type popupGate struct {
	L, R     bool
	Why      string
	MsL, MsR int64 // 诊断：该侧最近一个窗口还剩多少毫秒；锁存量记 1000
}

func (g popupGate) any() bool { return g.L || g.R }

// popupDetector 保存事件时刻与锁存值。方法都带 now，单测可用假时钟。
type popupDetector struct {
	mu sync.Mutex

	keyLAt, keyRAt   time.Time
	cardLAt, cardRAt time.Time
	osdAt, cclAt     time.Time

	tips      int       // 最近一次 ACC tips_id，255=无
	tipsAt    time.Time // tips 变为 116/188 的时刻（同值不刷新，防久挂）
	cclPrev   int       // 上一次 ACC 灯值，用于 6→4 边沿
	radar     int       // 0/1
	door      int       // 0/1
	nrem      int       // 0/1
	gear      int       // 1=D 2=N 3=R 4=P 0=未知
	menuL     int       // 左卡菜单开=1
	menuR     int       // 右卡菜单开=1
	call      int       // 来电响铃=1
	lastPoll  time.Time
	pollFails int
}

func newPopupDetector() *popupDetector {
	return &popupDetector{}
}

func (p *popupDetector) window(t *time.Time, now time.Time, d time.Duration) bool {
	return !t.IsZero() && now.Sub(*t) >= 0 && now.Sub(*t) < d
}

func (p *popupDetector) rem(t time.Time, now time.Time, d time.Duration) int64 {
	if t.IsZero() {
		return 0
	}
	ms := int64(d/time.Millisecond) - now.Sub(t).Milliseconds()
	if ms < 0 {
		return 0
	}
	return ms
}

// observeProperty 处理一条 ECluster PropertiesChanged 属性。
// name 兼容 vcu_current_gearlev / vcu-current-gearlev 两种命名（固件里两种都出现过）。
func (p *popupDetector) observeProperty(name string, v any, now time.Time) {
	n := strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	p.mu.Lock()
	defer p.mu.Unlock()

	switch {
	case strings.Contains(n, "host_icm_osdshow") || strings.Contains(n, "host_icm_osd_show"):
		p.osdAt = now
	case strings.Contains(n, "host_sws_rmute_button"):
		// 静音键实测比 ICM_OSDSHOW 早约 30ms（参考实现 21:06:28.885 → .917），
		// 先按右侧 OSD 预避让，等 OSD 事件到了再续窗。
		p.osdAt = now
	case strings.Contains(n, "host_icm_wheel_key") || strings.Contains(n, "host_icm_wheelkey"):
		if k, ok := wheelKeyOf(v); ok {
			p.wheelKey(k, now)
		}
	case strings.Contains(n, "host_icm_sync_signal"):
		p.syncSignal(v)
	case strings.Contains(n, "host_icm_allcard_refrsh"):
		// 原厂刷新全部卡片：可能伴随左右选择变化，补读两侧。
		wakeCardRead()
	case strings.Contains(n, "host_icm_bluetooth_phone"):
		if s, ok := statusOf(v); ok {
			p.call = boolInt(s == 1)
		}
	case strings.Contains(n, "host_egear_n_remind"):
		if k, ok := intOf(v); ok && (k == 0 || k == 1) {
			p.nrem = k
		}
	case strings.Contains(n, "host_bcm_door"):
		if any, ok := doorAny(v); ok {
			p.door = boolInt(any)
		}
	case strings.Contains(n, "host_vcu_current_gearlev"):
		if k, ok := intOf(v); ok && k >= 1 && k <= 4 {
			p.gear = k
		}
	case strings.Contains(n, "host_eradar_display_state"):
		if k, ok := intOf(v); ok && k >= 0 {
			p.radar = boolInt(k != 0)
		}
	case strings.Contains(n, "host_mcu_eautopilot_tips_id"):
		if k, ok := intOf(v); ok && k >= 0 && k <= 255 && k != p.tips {
			p.tips = k
			p.tipsAt = now
		}
	case strings.Contains(n, "host_mcu_eacc_cc_light"):
		if k, ok := intOf(v); ok && k >= 0 && k <= 7 {
			if p.cclPrev == 6 && k == 4 {
				p.cclAt = now
			}
			p.cclPrev = k
		}
	}
}

func (p *popupDetector) wheelKey(k int, now time.Time) {
	switch {
	case k >= 1000 && k <= 1003:
		p.keyLAt = now
	case k == 1081 || k == 1082:
		p.cardLAt = now
		wakeCardRead()
	case k == 1083 || k == 1084:
		p.cardRAt = now
		wakeCardRead()
	}
}

func (p *popupDetector) syncSignal(v any) {
	s := textOf(v)
	if s == "" {
		return
	}
	progress := jsonInt(s, `(?i)"?SyncProgress"?\s*[:=]\s*(-?\d+)`)
	if progress == 0 {
		// 菜单从开→关：ECluster 这时才把选择写回 persist.hmi.*，
		// 叫醒卡片读取循环；250ms 延迟在 watchCards 里做。
		if p.menuL != 0 || p.menuR != 0 {
			wakeCardRead()
		}
		p.menuL, p.menuR = 0, 0
		return
	}
	// 本固件实际发的是 {"SyncMode":"RightSwitchMode","SyncProgress":1}，
	// 不是 LeftSwitchMode/RightSwitchMode 数字字段；两种形态都认。
	if strings.Contains(s, "LeftSwitchMode") {
		p.menuL = 1
	}
	if strings.Contains(s, "RightSwitchMode") {
		p.menuR = 1
	}
	if m := jsonInt(s, `(?i)"?LeftSwitchMode"?\s*[:=]\s*(-?\d+)`); m != 0 {
		p.menuL = 1
	}
	if m := jsonInt(s, `(?i)"?RightSwitchMode"?\s*[:=]\s*(-?\d+)`); m != 0 {
		p.menuR = 1
	}
}

// cardSwitchBusy 原厂切卡流程进行中（切卡菜单开着 / 刚按切卡键的窗口）。
// 地图整块重绘在此期间让出原厂画面：菜单开着时 persist.hmi.* 还是旧值（地图 0），
// 光看属性会一直盖着原厂菜单，看着就是「切卡避让不行」。
func (p *popupDetector) cardSwitchBusy(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.menuL != 0 || p.menuR != 0 {
		return true
	}
	return p.window(&p.cardLAt, now, popupCardWindow) || p.window(&p.cardRAt, now, popupCardWindow)
}

// pollOK / pollFail 由 D-Bus 轮询线程调用。
func (p *popupDetector) pollOK(now time.Time) {
	p.mu.Lock()
	p.lastPoll = now
	p.pollFails = 0
	p.mu.Unlock()
}

func (p *popupDetector) pollFail(now time.Time) {
	p.mu.Lock()
	p.pollFails++
	if p.pollFails >= 10 || (!p.lastPoll.IsZero() && now.Sub(p.lastPoll) > popupBusStale) {
		// 总线不可用：锁存量全部清掉，窗口靠自身过期。
		p.radar, p.door, p.nrem, p.menuL, p.menuR, p.call = 0, 0, 0, 0, 0, 0
	}
	p.mu.Unlock()
}

// gate 计算当前左右侧是否要隐藏卡片。
func (p *popupDetector) gate(now time.Time) popupGate {
	p.mu.Lock()
	defer p.mu.Unlock()

	// 总线长时间没有任何成功读数：锁存量视为不可信，清掉（窗口仍按自身时间过期）。
	if !p.lastPoll.IsZero() && now.Sub(p.lastPoll) > popupBusStale {
		p.radar, p.door, p.nrem, p.menuL, p.menuR, p.call = 0, 0, 0, 0, 0, 0
	}

	gear := p.gear
	// R 档纯倒车不隐藏；N 档确认/开门弹窗是例外（参考实现 v0.3.60/0.3.95/0.3.99）。
	if gear == 3 && p.nrem == 0 && p.door == 0 {
		return popupGate{}
	}

	tipsOn := (p.tips == 116 || p.tips == 188) && p.window(&p.tipsAt, now, popupTipsWindow)
	cclOn := p.window(&p.cclAt, now, popupCclWindow)
	keyL := p.window(&p.keyLAt, now, popupKeyWindow)
	keyR := p.window(&p.keyRAt, now, popupKeyWindow)
	cardL := p.window(&p.cardLAt, now, popupCardWindow)
	cardR := p.window(&p.cardRAt, now, popupCardWindow)
	osd := p.window(&p.osdAt, now, popupOsdWindow)
	doorOn := p.door != 0 && gear != 4
	radarOn := p.radar != 0 && gear != 4

	l := tipsOn || cclOn || keyL || cardL || p.menuL != 0 || p.nrem != 0 || doorOn || radarOn
	r := osd || keyR || cardR || p.menuR != 0 || p.call != 0

	g := popupGate{L: l, R: r}
	if l {
		g.MsL = 1000
		if tipsOn {
			g.Why = "tips"
		} else if cclOn {
			g.Why = "ccl"
			g.MsL = p.rem(p.cclAt, now, popupCclWindow)
		} else if keyL {
			g.Why = "key"
			g.MsL = p.rem(p.keyLAt, now, popupKeyWindow)
		} else if cardL {
			g.Why = "cardL"
			g.MsL = p.rem(p.cardLAt, now, popupCardWindow)
		} else if p.menuL != 0 {
			g.Why = "menuL"
		} else if p.nrem != 0 {
			g.Why = "nrem"
		} else if doorOn {
			g.Why = "door"
		} else if radarOn {
			g.Why = "radar"
		}
	}
	if r {
		g.MsR = 1000
		if osd {
			g.Why = joinWhy(g.Why, "osd")
			g.MsR = p.rem(p.osdAt, now, popupOsdWindow)
		} else if keyR {
			g.Why = joinWhy(g.Why, "keyR")
			g.MsR = p.rem(p.keyRAt, now, popupKeyWindow)
		} else if cardR {
			g.Why = joinWhy(g.Why, "cardR")
			g.MsR = p.rem(p.cardRAt, now, popupCardWindow)
		} else if p.menuR != 0 {
			g.Why = joinWhy(g.Why, "menuR")
		} else if p.call != 0 {
			g.Why = joinWhy(g.Why, "call")
		}
	}
	return g
}

func joinWhy(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "+" + b
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------- 值解析（兼容 int/float/string/JSON 字符串） ----------

func intOf(v any) (int, bool) {
	// ECluster 的属性值是 (iiix)/(iisx) 结构：先取内层第 3 个元素（真正业务值）。
	// PropertiesChanged 里 godbus 会把它解成 []any，而不是裸 int/string。
	if a, ok := v.([]any); ok && len(a) >= 3 {
		return intOf(a[2])
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case uint32:
		return int(n), true
	case uint64:
		return int(n), true
	case float32:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	case []byte:
		s := strings.TrimSpace(string(n))
		if s == "" {
			return 0, false
		}
		i, _ := strconv.Atoi(s)
		return i, true
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int(f), true
		}
	}
	return 0, false
}

func textOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	// (iisx) 结构：优先取内层字符串（wheelKey/sync/phone 的 JSON 都在这里）。
	if a, ok := v.([]any); ok {
		if len(a) >= 3 {
			if s, ok := a[2].(string); ok {
				return s
			}
		}
		for _, e := range a {
			if s, ok := e.(string); ok {
				return s
			}
		}
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

var wheelKeyRe = regexp.MustCompile(`(?i)"?wheel_?key"?\s*[:=]\s*(-?\d+)`)

func wheelKeyOf(v any) (int, bool) {
	if k, ok := intOf(v); ok {
		return k, true
	}
	s := textOf(v)
	if m := wheelKeyRe.FindStringSubmatch(s); len(m) == 2 {
		if k, err := strconv.Atoi(m[1]); err == nil {
			return k, true
		}
	}
	return 0, false
}

var statusRe = regexp.MustCompile(`(?i)"?status"?\s*[:=]\s*(-?\d+)`)

func statusOf(v any) (int, bool) {
	if k, ok := intOf(v); ok {
		return k, true
	}
	s := textOf(v)
	if m := statusRe.FindStringSubmatch(s); len(m) == 2 {
		if k, err := strconv.Atoi(m[1]); err == nil {
			return k, true
		}
	}
	return 0, false
}

func doorAny(v any) (bool, bool) {
	if k, ok := intOf(v); ok {
		return k != 0, true
	}
	switch a := v.(type) {
	case []int32:
		for _, n := range a {
			if n != 0 {
				return true, true
			}
		}
		return false, true
	case []byte:
		for _, n := range a {
			if n != 0 {
				return true, true
			}
		}
		return false, true
	case []float64:
		for _, n := range a {
			if n != 0 {
				return true, true
			}
		}
		return false, true
	case []any:
		// (iiaix) 结构：内层数组在 index 2。
		if len(a) >= 3 {
			if any, ok := doorAny(a[2]); ok {
				return any, true
			}
		}
		for _, n := range a {
			if k, ok := intOf(n); ok && k != 0 {
				return true, true
			}
		}
		return false, true
	}
	s := textOf(v)
	var arr []float64
	if err := json.Unmarshal([]byte(s), &arr); err == nil {
		for _, n := range arr {
			if n != 0 {
				return true, true
			}
		}
		return false, true
	}
	// 兜底：把 JSON 里的数字都抠出来（四门数组常被包在结构里）
	nums := regexp.MustCompile(`-?\d+(?:\.\d+)?`).FindAllString(s, -1)
	for _, n := range nums {
		if f, err := strconv.ParseFloat(n, 64); err == nil && f != 0 {
			return true, true
		}
	}
	return false, len(nums) > 0
}

func jsonInt(s, re string) int {
	m := regexp.MustCompile(re).FindStringSubmatch(s)
	if len(m) != 2 {
		return 0
	}
	i, _ := strconv.Atoi(m[1])
	return i
}
