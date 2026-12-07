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

// 原厂左右卡映射：0=地图 1=音乐；助手导航卡跟地图，音乐卡跟音乐；
// 只有一侧已知时另一侧放对面；未知时回退配置。
func TestOEMCardSideMapping(t *testing.T) {
	cfg := defaultConfig()
	cfg.NavLeft = false // 配置默认：导航在右
	cfg.LyricLeft = boolPtr(true)

	cases := []struct {
		name      string
		l, r      int
		wantNav   bool // true=左
		wantLyric bool // true=左
	}{
		{"左音乐右地图", 1, 0, false, true},
		{"左地图右音乐", 0, 1, true, false},
		{"左地图右车况", 0, 2, true, false},
		{"左车况右音乐", 2, 1, true, false},
		{"左渲染右地图", 5, 0, false, true},
		{"左右都是地图", 0, 0, false, true}, // 无法区分，回退配置
		{"左右都是音乐", 1, 1, false, true}, // 无法区分，回退配置
		{"都不是地图音乐", 2, 3, false, true},
		{"单侧读不到", -1, 0, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot{cards: testCards(tc.l, tc.r)}
			if got := navSideLeft(cfg, s); got != tc.wantNav {
				t.Fatalf("navSideLeft = %v，want %v", got, tc.wantNav)
			}
			if got := lyricSideLeft(cfg, s); got != tc.wantLyric {
				t.Fatalf("lyricSideLeft = %v，want %v", got, tc.wantLyric)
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
	if !navSideLeft(cfg, s) {
		t.Fatal("导航卡应跟地图在左")
	}
	if lyricSideLeft(cfg, s) {
		t.Fatal("音乐卡应跟原厂音乐在右")
	}
}

// 读不到/越界时 status 必须标 unknown，实际侧别回退配置，不猜 0/1。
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
	if !doc.NavLeft {
		t.Fatalf("导航卡应回退配置到左: %+v", doc)
	}
	if doc.LyricSide != "right" {
		t.Fatalf("音乐卡应回退配置到右: %+v", doc)
	}

	// 还没开始读的零值不能当成「两侧都选了地图 0」。
	zero := snapshot{}
	doc = buildStatus(zero, cfg, true, false, "")
	if doc.CardKnown || doc.CardL != cardUnknown || doc.CardR != cardUnknown {
		t.Fatalf("零值应视为未知: %+v", doc)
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
	if rectNonEmpty(cv, 106, 600, 610, 626) == 0 {
		t.Fatal("左地图时应把导航卡画在左")
	}
	if rectNonEmpty(cv, 1311, 600, 1815, 626) != 0 {
		t.Fatal("左地图时不应把导航卡画在右")
	}
	if rectNonEmpty(cv, 1310, 458, 1800, 550) == 0 {
		t.Fatal("右音乐时应把音乐卡画在右")
	}
	if rectNonEmpty(cv, 110, 458, 600, 550) != 0 {
		t.Fatal("右音乐时不应把音乐卡画在左")
	}

	// 原厂左音乐、右地图 → 导航右、音乐左。
	s.cards = testCards(1, 0)
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 1311, 600, 1815, 626) == 0 {
		t.Fatal("右地图时应把导航卡画在右")
	}
	if rectNonEmpty(cv, 106, 600, 610, 626) != 0 {
		t.Fatal("右地图时不应把导航卡画在左")
	}
	if rectNonEmpty(cv, 110, 458, 600, 550) == 0 {
		t.Fatal("左音乐时应把音乐卡画在左")
	}
	if rectNonEmpty(cv, 1310, 458, 1800, 550) != 0 {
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
