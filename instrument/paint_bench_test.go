package main

import (
	"testing"
	"time"
)

func benchSnapshot() snapshot {
	s := sampleSnapshot()
	s.lyric = lyricInfo{cur: "给我你的爱 让我陪着你去未来", next: "给我你的爱 手拉着手不放开", title: "给我你的爱", artist: "Tank", pos: 0.42, playing: true}
	s.lyricOK = true
	s.tl = tlInfo{lights: [3]tlLight{{dir: 1, cur: 1, sec: 12}, {dir: 2, cur: 2, sec: 25}, {dir: 3, cur: 0}}, distM: 120, lim: 60}
	s.tlOK = true
	s.pwr, s.pwrOK = 15.2, true
	s.altM, s.altOK, s.satN = 120.5, true, 12
	s.gear, s.gearOK = 0, true
	s.speed, s.speedOK = 58, true
	s.cards = oemCards{L: 1, R: 0, At: time.Now()}
	return s
}

func benchCfg() Config {
	cfg := defaultConfig()
	cfg.Features.Volt = true
	cfg.Features.PwrBar = true
	cfg.Features.Alt = true
	cfg.Features.DynRange = true
	cfg.Features.LyricCard = boolPtr(true)
	cfg.Features.LyricBottom = false
	return cfg
}

func BenchmarkPaintFrameNight(b *testing.B) {
	cfg := benchCfg()
	s := benchSnapshot()
	cv := newCanvas()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cv.clearRect(rect{0, 0, frameW, frameH})
		paintFrame(cv, cfg, s, false, 1, true)
	}
}

func BenchmarkPaintFrameDay(b *testing.B) {
	cfg := benchCfg()
	s := benchSnapshot()
	cv := newCanvas()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cv.clearRect(rect{0, 0, frameW, frameH})
		paintFrame(cv, cfg, s, false, 1, false)
	}
}
