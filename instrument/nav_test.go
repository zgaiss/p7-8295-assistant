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

	// 导航切左侧：左侧弹窗收导航，右侧弹窗不影响。
	cfgL := defaultConfig()
	cfgL.NavLeft = true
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
