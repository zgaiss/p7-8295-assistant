package main

// ext → snapshot 折算的主机测试：数据来自长连接或 ext.json，字段语义必须一致。

import (
	"testing"
	"time"
)

func TestApplyExtMapsFields(t *testing.T) {
	cfg := defaultConfig()
	b := &box{}
	volt, night := 12.6, 1
	b.applyExt(cfg, ExtData{
		Volt:  &volt,
		Night: &night,
		BSD:   []int{0, 1},
		TPMS:  []float64{2.41, 2.42, 2.43, 2.44},
		Nav:   &ExtNav{DistM: 1200, TimeS: 300, Arrive: "18:30"},
		Lyric: &ExtLyric{Cur: "当前", Next: "下一句", Title: "歌名", Artist: "歌手", Pos: 0.5},
	}, 3*time.Second)
	s := b.s
	if !s.voltOK || s.volt != 12.6 {
		t.Fatalf("电压: ok=%v v=%v", s.voltOK, s.volt)
	}
	if s.bsdL || !s.bsdR {
		t.Fatalf("盲区: L=%v R=%v", s.bsdL, s.bsdR)
	}
	if !s.navOK || s.nav.distM != 1200 || s.nav.timeS != 300 || s.nav.arrive != "18:30" {
		t.Fatalf("导航: %+v ok=%v", s.nav, s.navOK)
	}
	if s.navAgeMs != 3000 {
		t.Fatalf("导航年龄没跟着写入: %d", s.navAgeMs)
	}
	if !s.lyricOK || s.lyric.cur != "当前" || s.lyric.next != "下一句" ||
		s.lyric.title != "歌名" || s.lyric.artist != "歌手" || s.lyric.pos != 0.5 {
		t.Fatalf("歌词: %+v ok=%v", s.lyric, s.lyricOK)
	}
	if !s.lyric.playing { // play 缺失 = 旧 APK，按播放中处理
		t.Fatal("play 缺失时应按播放中")
	}
	if b.tpExtAt.IsZero() {
		t.Fatal("高精度胎压没有记时")
	}
	if b.tpExt[3] != 2.44 {
		t.Fatalf("胎压: %+v", b.tpExt)
	}
	if s.extAgeMs != 3000 {
		t.Fatalf("ext 年龄: %d", s.extAgeMs)
	}
	if b.ext.Night == nil || *b.ext.Night != 1 {
		t.Fatal("日夜没有留到 b.ext（resolveNight 用它）")
	}
}

func TestApplyExtClearsMissingFields(t *testing.T) {
	cfg := defaultConfig()
	b := &box{}
	volt, night, play := 12.6, 0, 0
	b.applyExt(cfg, ExtData{Volt: &volt, Night: &night, BSD: []int{1, 1},
		Lyric: &ExtLyric{Cur: "a", Play: &play}}, 0)
	if b.s.lyric.playing {
		t.Fatal("play=0 必须按暂停处理")
	}
	// 新一帧没带电压/盲区/歌词：必须立刻清掉，不能留上一份（否则拔枪后电压一直挂着）
	b.applyExt(cfg, ExtData{Night: &night}, 0)
	if b.s.voltOK || b.s.navOK || b.s.lyricOK || b.s.bsdL || b.s.bsdR {
		t.Fatalf("缺失字段没清掉: %+v", b.s)
	}
	if b.ext.Night == nil || *b.ext.Night != 0 {
		t.Fatal("日夜应保留")
	}
}

func TestApplyExtKeepsBusBSD(t *testing.T) {
	cfg := defaultConfig()
	cfg.BSDSrc = "bus" // 盲区走仪表 DBus，车机 ext 不许覆盖
	b := &box{}
	b.s.bsdL, b.s.bsdR = true, false
	b.applyExt(cfg, ExtData{BSD: []int{0, 1}}, 0)
	if !b.s.bsdL || b.s.bsdR {
		t.Fatalf("bus 模式下车机盲区覆盖了本地值: L=%v R=%v", b.s.bsdL, b.s.bsdR)
	}
}

func TestExpireExtKeepsNight(t *testing.T) {
	cfg := defaultConfig()
	b := &box{}
	volt, night := 12.6, 1
	b.applyExt(cfg, ExtData{Volt: &volt, Night: &night, BSD: []int{1, 1},
		Nav: &ExtNav{DistM: 1, TimeS: 1}, Lyric: &ExtLyric{Cur: "x"}}, 0)
	b.expireExt(cfg)
	if b.s.voltOK || b.s.navOK || b.s.lyricOK || b.s.bsdL || b.s.bsdR {
		t.Fatalf("过期后车机字段应清空: %+v", b.s)
	}
	if b.ext.Night == nil || *b.ext.Night != 1 {
		t.Fatal("过期也要保留日夜")
	}
}

func TestExpireExtKeepsBusSOC(t *testing.T) {
	cfg := defaultConfig()
	b := &box{}
	// collectSlow 从仪表本地总线 socdisp 写入的 SOC 是动态续航的主来源
	b.s.soc, b.s.socOK = 80, true
	b.s.avg100, b.s.avg100OK = 13.8, true
	b.expireExt(cfg)
	if !b.s.socOK || b.s.soc != 80 {
		t.Fatalf("ext 过期不应清本地总线 SOC: ok=%v soc=%v", b.s.socOK, b.s.soc)
	}
	if b.s.avg100OK {
		t.Fatal("ext 过期应清掉车机 avg100（回退仪表平均能耗）")
	}
}

func TestApplyExtAgeTLCountdown(t *testing.T) {
	cfg := defaultConfig()
	b := &box{}
	e := ExtData{TL: &ExtTL{Ret: 0, DistM: 120, Lim: 60, Phases: []ExtTLPhase{
		{Dir: 1, Cur: 1, RemainMs: 10000},
	}}}
	b.applyExtAge(cfg, e, 2*time.Second)
	if !b.s.tlOK {
		t.Fatal("红绿灯应亮")
	}
	if got := b.s.tl.lights[0].sec; got != 8 {
		t.Fatalf("剩余秒数 = %v，期望 8（10s - 2s 观测延迟）", got)
	}
	// 相位走完且没有 nxt：必须熄灭，绝不显示负数
	b.applyExtAge(cfg, e, 12*time.Second)
	if b.s.tlOK {
		t.Fatal("相位走完应熄灭")
	}
	// 功能开关关掉：即便有数据也不画
	cfg.Features.TL = false
	b.applyExtAge(cfg, e, 0)
	if b.s.tlOK {
		t.Fatal("features.tl=false 时不应显示")
	}
}

func TestConfigLinkEnabled(t *testing.T) {
	var c Config
	if !c.LinkEnabled() {
		t.Fatal("config 没有 link 段（旧 APK 写的）必须按启用处理")
	}
	off := false
	c.Link.Enable = &off
	if c.LinkEnabled() {
		t.Fatal("显式 enable=false 必须关闭")
	}
	on := true
	c.Link.Enable = &on
	if !c.LinkEnabled() {
		t.Fatal("显式 enable=true 应启用")
	}
	c.normalize()
	if c.Link.Port != 9003 {
		t.Fatalf("缺省端口 normalize 成 %d，期望 9003", c.Link.Port)
	}
	c.Link.Port = 70000
	c.normalize()
	if c.Link.Port != 9003 {
		t.Fatalf("越界端口应回落到 9003，实际 %d", c.Link.Port)
	}
}
