package main

import "testing"

// 胎压报警灯（get_host_tpms_sysfaultwarn）亮时：左侧一律不画（歌词/导航），
// 且不把卡片挪到右侧——侧别规则本身不变。
func TestTPMSWarnHidesLeft(t *testing.T) {
	s := sampleSnapshot()
	s.navOK = true
	s.lyric = lyricSample()
	s.lyricOK = true
	s.tpmsWarn = true
	cfg := defaultConfig() // navLeft=false：导航在右，歌词默认在左
	cfg.Features.Lyric = true

	cv := newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc := buildStatus(s, cfg, true, false, "")
	if doc.LyricSide != "left" {
		t.Fatalf("侧别不应因报警灯改变（不移动），got %q", doc.LyricSide)
	}
	if doc.LyricShown {
		t.Fatal("灯亮时左侧歌词不应绘制")
	}
	if rectNonEmpty(cv, 110, 458, 600, 590) != 0 {
		t.Fatal("左侧卡片区域应保持空")
	}
	if !doc.NavShown {
		t.Fatal("右侧导航卡不应受影响")
	}

	// 导航在左时同样不画
	c2 := defaultConfig()
	c2.NavLeft = true
	cv = newCanvas()
	paintFrame(cv, c2, s, true, 0, true)
	doc = buildStatus(s, c2, true, false, "")
	if doc.NavShown {
		t.Fatal("灯亮时左侧导航卡也不应绘制")
	}
	// 导航在左 → 歌词在右，不受影响
	if !doc.LyricShown {
		t.Fatal("右侧歌词应正常绘制")
	}

	// 灯灭：恢复
	s.tpmsWarn = false
	cv = newCanvas()
	paintFrame(cv, cfg, s, true, 0, true)
	doc = buildStatus(s, cfg, true, false, "")
	if !doc.LyricShown || !doc.NavShown {
		t.Fatalf("灯灭后应恢复绘制: %+v", doc)
	}
}
