package main

import (
	"testing"
	"time"
)

func drainCardWake() {
	for {
		select {
		case <-cardWake:
		default:
			return
		}
	}
}

func testCards(l, r int) oemCards { return oemCards{L: l, R: r, At: time.Now()} }

func TestParseCardValue(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"0\n", 0, true},
		{" 1 ", 1, true},
		{"4", 4, true},
		{"5\n", 5, true},
		{"6\n", cardUnknown, false},
		{"-1\n", cardUnknown, false},
		{"", cardUnknown, false},
		{"x\n", cardUnknown, false},
	} {
		got, ok := parseCardValue(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("parseCardValue(%q) = (%d,%v)，want (%d,%v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// 原厂左右卡映射：0=地图 1=音乐；助手导航卡只在选中地图侧显示，
// 音乐卡只在选中音乐侧显示；其他卡/读不到/同卡两侧都严格门控。
func TestOEMCardSideMapping(t *testing.T) {
	cfg := defaultConfig()
	cfg.NavLeft = false // 配置默认：导航在右
	cfg.LyricLeft = boolPtr(true)

	cases := []struct {
		name          string
		l, r          int
		wantNav       bool
		wantNavOK     bool
		wantMusic     bool
		wantMusicOK   bool
		wantLyricSide string
	}{
		{"左音乐右地图", 1, 0, false, true, true, true, "left"},
		{"左地图右音乐", 0, 1, true, true, false, true, "right"},
		{"左地图右车况", 0, 2, true, true, false, false, "none"},
		{"左车况右音乐", 2, 1, false, false, false, true, "right"},
		{"左渲染右地图", 5, 0, false, true, false, false, "none"},
		{"左右都是地图", 0, 0, false, true, false, false, "none"}, // 地图两侧都有，按配置侧放导航
		{"左右都是音乐", 1, 1, false, false, true, true, "left"},  // 音乐两侧都有，按配置侧放音乐
		{"都不是地图音乐", 2, 3, false, false, false, false, "none"},
		{"单侧读不到", -1, 0, false, false, false, false, "none"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot{cards: testCards(tc.l, tc.r)}
			if got, ok := navSideLeft(cfg, s); got != tc.wantNav || ok != tc.wantNavOK {
				t.Fatalf("navSideLeft = (%v,%v)，want (%v,%v)", got, ok, tc.wantNav, tc.wantNavOK)
			}
			if got, ok := s.cards.musicSide(cfg); got != tc.wantMusic || ok != tc.wantMusicOK {
				t.Fatalf("musicSide = (%v,%v)，want (%v,%v)", got, ok, tc.wantMusic, tc.wantMusicOK)
			}
			if got := lyricSideName(cfg, s); got != tc.wantLyricSide {
				t.Fatalf("lyricSideName = %q，want %q", got, tc.wantLyricSide)
			}
		})
	}
}

// 导航卡真在画时，音乐卡必须在对侧（即使原厂状态暂时同卡）。
func TestLyricSideAvoidsVisibleNav(t *testing.T) {
	cfg := defaultConfig()
	cfg.Features.Nav = true
	cfg.NavLeft = true // 原厂地图在左
	s := snapshot{
		cards: testCards(0, 1), // 地图左、音乐右
		navOK: true,
	}
	if left, ok := navSideLeft(cfg, s); !ok || !left {
		t.Fatal("导航卡应跟地图在左")
	}
	if lyricSideLeft(cfg, s) {
		t.Fatal("音乐卡应跟原厂音乐在右")
	}
}

// 读不到/越界时 status 必须标 unknown，导航/音乐都不显示，不拿配置侧补位。
func TestOEMCardUnknownStatus(t *testing.T) {
	cfg := defaultConfig()
	cfg.NavLeft = true
	cfg.LyricLeft = boolPtr(false)
	s := snapshot{cards: testCards(cardUnknown, cardUnknown)}
	doc := buildStatus(s, cfg, true, false, "")
	if doc.CardKnown {
		t.Fatalf("读不到时应标未知: %+v", doc)
	}
	if doc.CardL != cardUnknown || doc.CardR != cardUnknown {
		t.Fatalf("未知原始值应为 -1: %+v", doc)
	}
	if doc.NavSelected || doc.MusicSelected {
		t.Fatalf("未知时不应选中导航/音乐: %+v", doc)
	}
	if doc.NavShown || doc.LyricShown {
		t.Fatalf("未知时不应绘制卡片: %+v", doc)
	}
	if doc.LyricSide != "none" {
		t.Fatalf("未知时 lyricSide 应为 none: %+v", doc)
	}

	// 还没开始读的零值不能当成「两侧都选了地图 0」。
	zero := snapshot{}
	doc = buildStatus(zero, cfg, true, false, "")
	if doc.CardKnown || doc.CardL != cardUnknown || doc.CardR != cardUnknown {
		t.Fatalf("零值应视为未知: %+v", doc)
	}
	if doc.NavSelected || doc.MusicSelected || doc.NavShown || doc.LyricShown {
		t.Fatalf("零值不应显示卡片: %+v", doc)
	}
}

// 切卡菜单关闭/切卡键要叫醒读取循环；连续多次只合并成一次。
func TestCardWakeOnSwitch(t *testing.T) {
	drainCardWake()
	p := newPopupDetector()
	p.observeProperty("host_icm_sync_signal",
		`{"LeftSwitchMode":1,"RightSwitchMode":0,"SyncProgress":1}`, time.Now())
	p.observeProperty("host_icm_sync_signal",
		`{"LeftSwitchMode":0,"RightSwitchMode":0,"SyncProgress":0}`, time.Now())
	select {
	case <-cardWake:
	default:
		t.Fatal("菜单关闭后应叫醒卡片读取")
	}

	drainCardWake()
	p.wheelKey(1081, time.Now())
	select {
	case <-cardWake:
	default:
		t.Fatal("左切卡键应叫醒卡片读取")
	}
	drainCardWake()
}

func TestCardStatusKnown(t *testing.T) {
	cfg := defaultConfig()
	s := snapshot{cards: testCards(1, 0)}
	doc := buildStatus(s, cfg, true, false, "")
	if !doc.CardKnown || doc.CardL != 1 || doc.CardR != 0 {
		t.Fatalf("status 未带原厂卡片值: %+v", doc)
	}
	if doc.NavLeft {
		t.Fatalf("左音乐右地图时导航卡应在右: %+v", doc)
	}
	if doc.LyricSide != "left" {
		t.Fatalf("左音乐右地图时音乐卡应在左: %+v", doc)
	}
}

// 端到端：原厂左右卡对调后，助手导航卡/音乐卡必须整组换边。
func TestOEMCardsMovePaintSides(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.nav = navInfo{distM: 12800, timeS: 840, arrive: "09:10"}
	s.lyricOK = true
	s.lyric = lyricSample()
	cfg := defaultConfig()
	cfg.Features.LyricBg = false

	// 原厂左地图、右音乐 → 导航左、音乐右。
	s.cards = testCards(0, 1)
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc := buildStatus(s, cfg, true, false, "")
	if !doc.NavSelected || !doc.NavShown || !doc.NavLeft {
		t.Fatalf("左地图时导航应在左: %+v", doc)
	}
	if doc.LyricSide != "right" || !doc.LyricShown {
		t.Fatalf("右音乐时音乐卡应在右: %+v", doc)
	}
	if rectNonEmpty(cv, 1310, 470, 1800, 550) == 0 {
		t.Fatal("右音乐时应把音乐卡画在右")
	}
	if rectNonEmpty(cv, 110, 470, 600, 550) != 0 {
		t.Fatal("右音乐时不应把音乐卡画在左")
	}

	// 原厂左音乐、右地图 → 导航右、音乐左。
	s.cards = testCards(1, 0)
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc = buildStatus(s, cfg, true, false, "")
	if !doc.NavSelected || !doc.NavShown || doc.NavLeft {
		t.Fatalf("右地图时导航应在右: %+v", doc)
	}
	if doc.LyricSide != "left" || !doc.LyricShown {
		t.Fatalf("左音乐时音乐卡应在左: %+v", doc)
	}
	if rectNonEmpty(cv, 110, 470, 600, 550) == 0 {
		t.Fatal("左音乐时应把音乐卡画在左")
	}
	if rectNonEmpty(cv, 1310, 470, 1800, 550) != 0 {
		t.Fatal("左音乐时不应把音乐卡画在右")
	}
}

// 本固件切卡菜单是 SyncMode 字符串形态；菜单关闭时也要叫醒重读。
func TestSyncModeStringWakesOnClose(t *testing.T) {
	drainCardWake()
	p := newPopupDetector()
	p.observeProperty("host_icm_sync_signal",
		`{"SyncMode":"LeftSwitchMode","msgId":"","SyncProgress":1}`, time.Now())
	if p.menuL == 0 {
		t.Fatal("SyncMode=LeftSwitchMode 应记为左菜单打开")
	}
	p.observeProperty("host_icm_sync_signal",
		`{"SyncMode":"LeftSwitchMode","msgId":"","SyncProgress":0}`, time.Now())
	if p.menuL != 0 {
		t.Fatal("菜单关闭后应清锁存")
	}
	select {
	case <-cardWake:
	default:
		t.Fatal("SyncMode 菜单关闭后应叫醒卡片读取")
	}
	drainCardWake()
}

// 原厂切到车况/能耗/里程等非导航音乐卡时：导航/音乐必须整卡消失，不能补位残留。
func TestStrictHideWhenOtherCards(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.nav = navInfo{distM: 12800, timeS: 840, arrive: "09:10"}
	s.lyricOK = true
	s.lyric = lyricSample()
	cfg := defaultConfig()
	cfg.Features.LyricBg = false

	// 左车况(2)/右能耗(3)：两张都不该出现。
	s.cards = testCards(2, 3)
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc := buildStatus(s, cfg, true, false, "")
	if doc.NavSelected || doc.MusicSelected || doc.NavShown || doc.LyricShown {
		t.Fatalf("非导航/音乐卡时不应显示: %+v", doc)
	}
	if rectNonEmpty(cv, 106, 600, 610, 626) != 0 || rectNonEmpty(cv, 1311, 600, 1815, 626) != 0 {
		t.Fatal("非导航/音乐卡时不应画导航卡")
	}
	if rectNonEmpty(cv, 110, 458, 600, 550) != 0 || rectNonEmpty(cv, 1310, 458, 1800, 550) != 0 {
		t.Fatal("非导航/音乐卡时不应画音乐卡")
	}

	// 左车况(2)/右音乐(1)：音乐在右，导航不显示。
	s.cards = testCards(2, 1)
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc = buildStatus(s, cfg, true, false, "")
	if doc.NavSelected || doc.NavShown {
		t.Fatalf("右音乐/左车况时导航不应显示: %+v", doc)
	}
	if !doc.MusicSelected || !doc.LyricShown || doc.LyricSide != "right" {
		t.Fatalf("右音乐时音乐卡应在右: %+v", doc)
	}
	if rectNonEmpty(cv, 106, 600, 610, 626) != 0 {
		t.Fatal("导航卡不应出现在左侧")
	}

	// 左地图(0)/右车况(2)：导航在左，音乐不显示。
	s.cards = testCards(0, 2)
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc = buildStatus(s, cfg, true, false, "")
	if !doc.NavSelected || !doc.NavShown || doc.NavLeft != true {
		t.Fatalf("左地图时导航应在左: %+v", doc)
	}
	if doc.MusicSelected || doc.LyricShown {
		t.Fatalf("右车况时音乐不应显示: %+v", doc)
	}
	if rectNonEmpty(cv, 110, 458, 600, 550) != 0 || rectNonEmpty(cv, 1310, 458, 1800, 550) != 0 {
		t.Fatal("音乐卡不应出现")
	}
}

// 切到非导航/音乐卡时，模拟守护进程的“清上一帧脏区 → 重画”，旧卡像素必须被清掉。
func TestStrictSwitchClearsOldCardPixels(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.nav = navInfo{distM: 12800, timeS: 840, arrive: "09:10"}
	s.lyricOK = true
	s.lyric = lyricSample()
	cfg := defaultConfig()
	cfg.Features.LyricBg = false

	// 先画 左地图/右音乐。
	s.cards = testCards(0, 1)
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 106, 553, 610, 626) == 0 || rectNonEmpty(cv, 1310, 458, 1800, 590) == 0 {
		t.Fatal("前置帧应画出导航/音乐卡")
	}

	// 模拟 daemon：清上一帧脏区再画左车况/右能耗。
	prev := cv.dirty
	cv.clearRect(prev)
	cv.dirty = rect{}
	s.cards = testCards(2, 3)
	paintFrame(cv, cfg, s, true, 0, true)

	if n := rectNonEmpty(cv, 106, 553, 610, 626); n != 0 {
		t.Fatalf("左侧导航旧像素残留 %d", n)
	}
	if n := rectNonEmpty(cv, 1311, 553, 1815, 626); n != 0 {
		t.Fatalf("右侧导航旧像素残留 %d", n)
	}
	if n := rectNonEmpty(cv, 110, 458, 600, 590); n != 0 {
		t.Fatalf("左侧音乐旧像素残留 %d", n)
	}
	if n := rectNonEmpty(cv, 1310, 458, 1800, 590); n != 0 {
		t.Fatalf("右侧音乐旧像素残留 %d", n)
	}
}

// 底部音乐卡字体缩放：0.8~1.3，缺失/越界回到 1；只缩字号，不影响卡片位置。
func TestLyricCardScale(t *testing.T) {
	cfg := defaultConfig()
	if got := lyricCardScale(cfg); got != 1 {
		t.Fatalf("默认缩放应为 1，got %v", got)
	}
	cfg.LyricCardScale = 1.3
	if got := lyricCardScale(cfg); got != 1.3 {
		t.Fatalf("1.3 应保留，got %v", got)
	}
	cfg.LyricCardScale = 0
	if got := lyricCardScale(cfg); got != 1 {
		t.Fatalf("缺失应回到 1，got %v", got)
	}
	cfg.LyricCardScale = 2
	if got := lyricCardScale(cfg); got != 1.3 {
		t.Fatalf("越界应钳到 1.3，got %v", got)
	}

	s := sampleSnapshot()
	s.lyricOK = true
	s.lyric = lyricSample()
	cfg = defaultConfig()
	cfg.LyricCardScale = 1.3
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	// 放大后卡片位置不变：卡外仍是空的，卡内有字。
	if rectNonEmpty(cv, 110, 450, 600, 670) == 0 {
		t.Fatal("放大后卡片内应有内容")
	}
	if rectNonEmpty(cv, 90, 440, 110, 660) != 0 || rectNonEmpty(cv, 600, 440, 620, 660) != 0 {
		t.Fatal("缩放不应把卡片/文字移出原卡位")
	}
}

// 关闭弹窗避让时：导航照常显示，音乐卡仍放导航对面，不能因 s.pop 把导航判成隐藏。
func TestPopupHideOffKeepsMusicOpposite(t *testing.T) {
	s := sampleSnapshot()
	s.cards = testCards(0, 1) // 地图左、音乐右
	s.navOK = true
	s.pop = popupGate{L: true}
	cfg := defaultConfig()
	off := false
	cfg.Features.PopupHide = &off
	if !navCardVisible(cfg, s) {
		t.Fatal("关闭弹窗避让后导航应视为可见")
	}
	if lyricSideLeft(cfg, s) {
		t.Fatal("音乐卡应保持在导航对面（右）")
	}
}

func TestBottomItemsNormalize(t *testing.T) {
	if got := normalizeBottom(nil); len(got) != 4 || got[0] != "odo" {
		t.Fatalf("缺失应回退默认 4 项: %v", got)
	}
	got := normalizeBottom([]string{"odo", "bogus", "soc", "range", "outside", "x"})
	if len(got) != 4 || got[0] != "odo" || got[1] != "" || got[2] != "soc" || got[3] != "range" {
		t.Fatalf("非法项应清空并固定 4 项: %v", got)
	}
	empty := normalizeBottom([]string{"", "", "", ""})
	if len(empty) != 4 || empty[0] != "" {
		t.Fatalf("四项都选不显示时应保留空槽: %v", empty)
	}
}

func TestBottomValueFormat(t *testing.T) {
	s := sampleSnapshot()
	s.odo, s.odoOK = 12345.6, true
	if l, v, u, ok := bottomValue(s, "odo", Config{}); !ok || l != "总里程" || v != "12346" || u != "km" {
		t.Fatalf("总里程格式错: %s %s %s %v", l, v, u, ok)
	}
	if _, _, _, ok := bottomValue(s, "soc", Config{}); ok {
		t.Fatal("无电量数据时不应 ok")
	}
}
