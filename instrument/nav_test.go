package main

import "testing"

func TestNavCardXs(t *testing.T) {
	x1, x2 := navCardXs(false)
	if x1 != navCardX1 || x2 != navCardX2 {
		t.Fatalf("右侧位置错: %v %v", x1, x2)
	}
	l1, l2 := navCardXs(true)
	if l1 != 106 || l2 != 409 {
		t.Fatalf("左侧镜像位置错: %v %v", l1, l2)
	}
	// 整组镜像：左卡组右沿到屏右沿 == 右卡组左沿到屏左沿
	if frameW-(l2+navCardW) != x1 || frameW-(l1+navCardW) != x2 {
		t.Fatalf("左右不是整组镜像: L=(%v,%v) R=(%v,%v)", l1, l2, x1, x2)
	}
}

func rectNonEmpty(cv *canvas, x0, y0, x1, y1 int) int {
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if cv.img.RGBAAt(x, y).A > 0 {
				n++
			}
		}
	}
	return n
}

func TestPopupHidesNavByActualSide(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.nav = navInfo{distM: 12800, timeS: 840, arrive: "09:10"}

	// 右侧（默认）：右侧弹窗收导航，左侧弹窗不影响。
	cfgR := defaultConfig()
	cv := newCanvas()
	s.pop = popupGate{}
	paintFrame(cv, cfgR, s, true, 0, true)
	if rectNonEmpty(cv, 106, 553, 610, 626) != 0 {
		t.Fatal("默认不应在左侧画导航")
	}
	if rectNonEmpty(cv, 1311, 553, 1815, 626) == 0 {
		t.Fatal("默认应在右侧画导航")
	}
	s.pop = popupGate{L: true}
	cv = newCanvas()
	paintFrame(cv, cfgR, s, true, 0, true)
	if rectNonEmpty(cv, 1311, 553, 1815, 626) == 0 {
		t.Fatal("左侧弹窗不应收右侧导航")
	}
	s.pop = popupGate{R: true}
	cv = newCanvas()
	paintFrame(cv, cfgR, s, true, 0, true)
	if rectNonEmpty(cv, 1311, 553, 1815, 626) != 0 {
		t.Fatal("右侧弹窗应收右侧导航")
	}

	// 原厂地图切到左侧：左侧弹窗收导航，右侧弹窗不影响。
	cfgL := defaultConfig()
	s.cards = testCards(0, 1)
	s.pop = popupGate{L: true}
	cv = newCanvas()
	paintFrame(cv, cfgL, s, true, 0, true)
	if rectNonEmpty(cv, 106, 553, 610, 626) != 0 {
		t.Fatal("左侧弹窗应收左侧导航")
	}
	s.pop = popupGate{R: true}
	cv = newCanvas()
	paintFrame(cv, cfgL, s, true, 0, true)
	if rectNonEmpty(cv, 106, 553, 610, 626) == 0 {
		t.Fatal("右侧弹窗不应收左侧导航")
	}
}

func TestPopupHidesLyricByActualSide(t *testing.T) {
	s := sampleSnapshot()
	s.lyricOK = true
	s.lyric = lyricSample()
	cfg := defaultConfig()
	cfg.Features.LyricBg = false
	cfg.Features.LyricCard = boolPtr(false) // 本用例测旧版拖拽歌词

	// 默认歌词在左半边 → 左侧弹窗隐藏。
	s.pop = popupGate{L: true}
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 60, 0, 760, 200) != 0 {
		t.Fatal("左侧弹窗应收左侧歌词")
	}

	// 拖到右半边 → 右侧弹窗隐藏，左侧弹窗不影响。
	cfg.LyricPos.DX = 1100
	s.pop = popupGate{L: true}
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 1150, 10, 1850, 200) == 0 {
		t.Fatal("左侧弹窗不应收右侧歌词")
	}
	s.pop = popupGate{R: true}
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 1150, 10, 1850, 200) != 0 {
		t.Fatal("右侧弹窗应收右侧歌词")
	}
}

func TestPopupHideConfigDefault(t *testing.T) {
	c := defaultConfig()
	if !c.Features.popupHide() {
		t.Fatal("弹窗避让默认应开启")
	}
	off := false
	c.Features.PopupHide = &off
	if c.Features.popupHide() {
		t.Fatal("显式 false 应关闭")
	}
	if c.NavLeft {
		t.Fatal("导航默认应在右侧")
	}
}

func TestPopupHideSwitchOff(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.nav = navInfo{distM: 12800, timeS: 840, arrive: "09:10"}
	s.pop = popupGate{R: true}
	cfg := defaultConfig()
	off := false
	cfg.Features.PopupHide = &off
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 1311, 553, 1815, 626) == 0 {
		t.Fatal("关闭弹窗避让后不应隐藏导航")
	}
}

func TestMusicCardAutoSide(t *testing.T) {
	s := sampleSnapshot() // 默认原厂左音乐/右地图
	if !musicCardSelected(defaultConfig(), s) || !lyricSideLeft(defaultConfig(), s) {
		t.Fatal("左音乐时应显示音乐卡并在左")
	}
	// 原厂左地图/右音乐：音乐卡跟着到右。
	s.cards = testCards(0, 1)
	if !musicCardSelected(defaultConfig(), s) || lyricSideLeft(defaultConfig(), s) {
		t.Fatal("右音乐时音乐卡应在右")
	}
	// 原厂没有选音乐：整卡不显示，侧别不再由导航/配置推断。
	s.cards = testCards(2, 0)
	if musicCardSelected(defaultConfig(), s) {
		t.Fatal("没选音乐卡时不应显示音乐卡")
	}
	if lyricSideName(defaultConfig(), s) != "none" {
		t.Fatalf("没选音乐卡时 lyricSide 应为 none，got %q", lyricSideName(defaultConfig(), s))
	}
}

func TestMusicCardRenderingAndPopup(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.lyricOK = true
	s.lyric = lyricSample()
	cfg := defaultConfig()

	// 导航在右 → 音乐卡在左；右侧为空。
	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 110, 458, 600, 590) == 0 {
		t.Fatal("音乐卡应画在左侧")
	}
	if rectNonEmpty(cv, 1310, 460, 1800, 550) != 0 {
		t.Fatal("导航在右时右侧不应有音乐卡")
	}

	// 原厂左地图/右音乐 → 音乐卡到右。
	s.cards = testCards(0, 1)
	c := defaultConfig()
	cv = newCanvas()
	paintFrame(cv, c, s, true, 0, true)
	if rectNonEmpty(cv, 1310, 460, 1800, 550) == 0 {
		t.Fatal("导航在左时音乐卡应在右")
	}

	// 左侧弹窗收起左侧音乐卡。
	s.pop = popupGate{L: true}
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	if rectNonEmpty(cv, 110, 458, 600, 590) != 0 {
		t.Fatal("左侧弹窗应收起左侧音乐卡")
	}
}

func TestMusicCardNoLyricsPlaceholder(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.lyricOK = true
	s.lyric = lyricInfo{title: "歌名", artist: "歌手", playing: true}
	cv := newCanvas()
	paintFrame(cv, defaultConfig(), s, true, 0, true)
	if rectNonEmpty(cv, 110, 458, 600, 590) == 0 {
		t.Fatal("有歌名无 LRC 也应画音乐卡占位")
	}
}

// status.json 的 navShown / lyricShown 必须反映"本帧真的画了没有"，而不是配置。
func TestStatusDrawnFlags(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.lyric = lyricSample()
	s.lyricOK = true
	cfg := defaultConfig()
	cfg.Features.Lyric = true
	cfg.NavLeft = false // 导航卡在右

	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc := buildStatus(s, cfg, true, false, "")
	if !doc.NavShown || !doc.LyricShown {
		t.Fatalf("两张卡都在画时 navShown/lyricShown 应为 true: %+v", doc)
	}
	// 导航在右 → 音乐卡自动放左
	if doc.LyricSide != "left" {
		t.Fatalf("导航在右时音乐卡应在左，got %q", doc.LyricSide)
	}

	// 左侧弹窗：只收起左侧音乐卡，导航卡（右）不受影响
	s.pop = popupGate{L: true}
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc = buildStatus(s, cfg, true, false, "")
	if doc.LyricShown {
		t.Fatal("同侧弹窗时 lyricShown 应为 false")
	}
	if !doc.NavShown {
		t.Fatal("异侧导航卡应保持显示")
	}

	// 没有歌词数据：音乐卡不画
	s2 := sampleSnapshot()
	s2.navOK = true
	s2.lyricOK = false
	cv = newCanvas()
	paintFrame(cv, cfg, s2, true, 0, true)
	doc = buildStatus(s2, cfg, true, false, "")
	if doc.LyricShown || !doc.NavShown {
		t.Fatalf("无歌词时只应有导航卡: %+v", doc)
	}

	// 屏幕关闭：两张卡都不算"显示"
	doc = buildStatus(s, cfg, false, false, "")
	if doc.NavShown || doc.LyricShown {
		t.Fatal("screenOn=false 时不应报告卡片已显示")
	}
}
