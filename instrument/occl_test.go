package main

import "testing"

// fakeBG 按固定颜色返回 fb0 像素，用来模拟「车身灰」和「普通背景」。
type fakeBG struct{ r, g, b uint8 }

func (f fakeBG) at(x, y int) (uint8, uint8, uint8, bool) { return f.r, f.g, f.b, true }

func TestOcclDetect(t *testing.T) {
	defer func() { occlHits, occlActive = 0, false }()

	// 车身灰：在采样区里应判成「有面板」，且要连续 3 帧才置位
	car := fakeBG{110, 118, 124}
	if f, ok := occlGray(car); !ok || f < 0.9 {
		t.Fatalf("车身灰占比 = %v ok=%v，want ≥0.9", f, ok)
	}
	occlHits, occlActive = 0, false
	if detectOEMLeft(car) {
		t.Fatal("首帧不应立即置位")
	}
	if detectOEMLeft(car) {
		t.Fatal("第二帧不应置位")
	}
	if !detectOEMLeft(car) {
		t.Fatal("连续 3 帧应置位")
	}

	// 普通暗背景：比例应远低于阈值，并清除状态
	dark := fakeBG{12, 14, 18}
	if f, _ := occlGray(dark); f > 0.1 {
		t.Fatalf("暗背景占比 %v，want ≤0.1", f)
	}
	detectOEMLeft(dark)
	if occlActive {
		t.Fatal("暗背景应清除 occlActive")
	}

	// 浅色底图（白天）：也不应误判
	light := fakeBG{228, 234, 244}
	if f, _ := occlGray(light); f > 0.1 {
		t.Fatalf("浅背景占比 %v，want ≤0.1", f)
	}
}

// 左侧被原厂胎压面板占用时：默认侧让到右；右被导航占着时整卡收起。
func TestLyricYieldsToOemLeft(t *testing.T) {
	old := occlActive
	defer func() { occlActive = old; occlHits = 0 }()

	s := sampleSnapshot()
	s.navOK = false
	s.lyric = lyricSample()
	s.lyricOK = true
	cfg := defaultConfig()
	cfg.Features.Lyric = true

	// 先喂 3 帧让检测置位（滞回），再在新画布上断言最终一帧
	car := fakeBG{110, 118, 124}
	warm := newCanvas()
	warm.bg = car
	for i := 0; i < 3; i++ {
		paintFrame(warm, cfg, s, true, 0, true)
	}
	if !occlActive {
		t.Fatal("3 帧后应判定左侧被原厂面板占用")
	}

	cv := newCanvas()
	cv.bg = car
	paintFrame(cv, cfg, s, true, 0, true)
	doc := buildStatus(s, cfg, true, false, "")
	if !doc.LyricShown || doc.LyricSide != "right" || !doc.OemLeft {
		t.Fatalf("应显示在右侧且 oemLeft=true: %+v", doc)
	}
	if rectNonEmpty(cv, 110, 458, 600, 590) != 0 {
		t.Fatal("左侧不应再画卡")
	}
	if rectNonEmpty(cv, 1310, 458, 1800, 590) == 0 {
		t.Fatal("右侧应画卡")
	}

	// 导航在右：卡片判在左，但左边被占 → 整卡收起
	c2 := defaultConfig()
	c2.NavLeft = false
	s.navOK = true
	cv2 := newCanvas()
	cv2.bg = car
	paintFrame(cv2, c2, s, true, 0, true)
	doc = buildStatus(s, c2, true, false, "")
	if doc.LyricShown {
		t.Fatalf("左右都没位时歌词应收起: %+v", doc)
	}
}
