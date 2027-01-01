package main

// 车机 ext 数据（电压/导航/日夜/歌词/盲区/高精度胎压/红绿灯）落到 snapshot 的折算。
//
// 数据有两个来源，字段语义必须完全一致：
//   - 长连接（link_srv.go，HTTP POST /v1/ext）：常态通路，只走内存；
//   - ext.json 文件（旧 APK、或长连接断开后的兜底）。
//
// 时效一律按「仪表本地观测到的时刻」算（收到时刻 / 文件 mtime），不用车机写的 ts：
// 车机是中控本地时间、仪表走 UTC，两边差 8 小时，直接比会永远过期（历史坑）。
//
// 放在无平台约束的文件里，主机测试可以直接构造 box 断言这里的行为。

import "time"

// applyExt 把一份 ext 完整落到 snapshot（内部加锁，调用方不持锁）。
func (b *box) applyExt(cfg Config, ext ExtData, age time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.ext = ext
	b.s.extAgeMs = age.Milliseconds()
	// 盲区：默认只认车机 CarProperty 推来的 SCU_BSD_WARNING，
	// ext 一到就立即更新，不必等 collectSlow 的 2 秒慢通道。
	if cfg.BSDSrc == "bus" {
		// 交给 collectSlow 用仪表 DBus
	} else if len(ext.BSD) >= 2 {
		b.s.bsdL, b.s.bsdR = ext.BSD[0] > 0, ext.BSD[1] > 0
	} else {
		b.s.bsdL, b.s.bsdR = false, false
	}
	if ext.Volt != nil {
		b.s.volt, b.s.voltOK = *ext.Volt, true
	} else {
		b.s.voltOK = false
	}
	// 海拔：车机 GPS 高程。范围门与参考实现一致（-500~9000m），越界当无效。
	if ext.AltM != nil && *ext.AltM > -500 && *ext.AltM < 9000 {
		b.s.altM, b.s.altOK = *ext.AltM, true
	} else {
		b.s.altOK = false
	}
	if ext.Appt != nil && ext.Appt.H >= 0 && ext.Appt.H <= 23 && ext.Appt.M >= 0 && ext.Appt.M <= 59 &&
		ext.Appt.On {
		b.s.extApptH, b.s.extApptM = ext.Appt.H, ext.Appt.M
		b.s.extApptOn = true
	} else {
		b.s.extApptH, b.s.extApptM = -1, -1
		b.s.extApptOn = false
	}
	b.s.extApptRaw = nil
	if ext.Appt != nil {
		b.s.extApptRaw = ext.Appt.Raw
	}
	if ext.SatN != nil && *ext.SatN >= 0 {
		b.s.satN = *ext.SatN
	} else {
		b.s.satN = -1
	}
	if ext.Odo != nil && *ext.Odo > 0 {
		b.s.odo, b.s.odoOK = *ext.Odo, true
	} else {
		b.s.odoOK = false
	}
	// SOC 缺失时不要清 socOK：车机代理重启/瞬断时 ext 会短暂不带 soc，
	// 一清就让动态续航"时不时消失"（2026-12-09 车主反馈）。
	// 失效由本地 socdisp 采集兜底，值一直有。
	if ext.SOC != nil && *ext.SOC >= 0 && *ext.SOC <= 100 {
		b.s.socExtVal, b.s.socExtOK = *ext.SOC, true
		// SOC 主来源是仪表本地总线 socdisp（collectSlow 每 2 秒无条件刷新）。
		// 车机 ext 的 SOC 只在本地还没有值时兜底：两边更新时刻不同（ext 毫秒级随时写、
		// 本地 2 秒一次），交替写入会让「动态续航」在两个数值之间来回反复跳
		// （2027-01-01 实拍 50% 电量时 272 ↔ 436 来回跳）。
		if !b.s.socOK {
			b.s.soc, b.s.socOK = *ext.SOC, true
		}
	}
	if ext.Range != nil && *ext.Range > 0 {
		b.s.rangeKm, b.s.rangeOK = *ext.Range, true
	} else {
		b.s.rangeOK = false
	}
	if ext.Outside != nil && *ext.Outside > -60 && *ext.Outside < 100 {
		b.s.outside, b.s.outsideOK = *ext.Outside, true
	} else {
		b.s.outsideOK = false
	}
	// 车机近百公里平均能耗（动态续航可选数据源）。车机无数据时接口会回 0 / -1 /
	// 82.3 之类的兜底值，1~60 kWh/100km 之外一律当无效，自动退回仪表本地平均能耗。
	if ext.Avg100 != nil && *ext.Avg100 > 1 && *ext.Avg100 < 60 {
		b.s.avg100, b.s.avg100OK = *ext.Avg100, true
	} else {
		b.s.avg100OK = false
	}
	if ext.Nav != nil && ext.Nav.DistM >= 0 && ext.Nav.TimeS >= 0 {
		b.s.nav = navInfo{distM: ext.Nav.DistM, timeS: ext.Nav.TimeS, arrive: ext.Nav.Arrive}
		b.s.navOK = true
		b.s.navAgeMs = age.Milliseconds()
	} else {
		b.s.navOK = false
	}
	// 歌词
	if ext.Lyric != nil && (ext.Lyric.Cur != "" || ext.Lyric.Next != "" ||
		ext.Lyric.Title != "" || ext.Lyric.Artist != "") {
		b.s.lyric = lyricInfo{
			cur: ext.Lyric.Cur, next: ext.Lyric.Next,
			title: ext.Lyric.Title, artist: ext.Lyric.Artist,
			pos: ext.Lyric.Pos,
			// 车机未上报 play（旧 APK）时保持显示，明确 play:0 才隐藏
			playing: ext.Lyric.Play == nil || *ext.Lyric.Play != 0,
		}
		b.s.lyricOK = true
	} else {
		b.s.lyricOK = false
	}
	// 车机推来的高精度胎压，覆盖总线上的 0.1 bar 粗值（见 collectSlow）
	if len(ext.TPMS) == 4 {
		ok := true
		for i, v := range ext.TPMS {
			if v < 0.5 || v > 5.0 {
				ok = false
				break
			}
			b.tpExt[i] = v
		}
		if ok {
			b.tpExtAt = time.Now()
		} else {
			b.tpExtAt = time.Time{}
		}
	} else {
		// 车机没在推高精度胎压（用户选了仪表总线）→ 立刻回落到总线值，
		// 不要等 120 秒窗口自然过期，否则状态里会一直显示 "car"
		b.tpExtAt = time.Time{}
	}
}

// expireExt 车机 ext 超时：只保留日夜（applyExt 已经落到 b.ext），
// 其余车机来源字段清除，仪表本地总线数据不受影响。
func (b *box) expireExt(cfg Config) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.s.voltOK, b.s.navOK, b.s.lyricOK = false, false, false
	b.s.odoOK, b.s.rangeOK, b.s.outsideOK = false, false, false
	// socOK 不清：SOC 主来源是仪表本地总线 socdisp（collectSlow 每 2 秒刷新，见 daemon.go），
	// 车机 ext 只是兜底。在这里清会被 watchExt 的 50ms 循环反复清零、而本地 2 秒才补一次，
	// 表现为断数据桥后动态续航每 2 秒闪一下（实车反馈）。
	b.s.avg100OK = false
	if cfg.BSDSrc != "bus" { // 车机不再推 ext 时清掉盲区，避免圆弧一直亮着
		b.s.bsdL, b.s.bsdR = false, false
	}
}

// applyExtAge 每轮重算时效与红绿灯倒计时（ext 内容没变也要走）。
//
// 红绿灯必须每轮重算：车机只在相位变化时推包，盘上的秒数要一直往下走。
// 这里用本地时钟差值把剩余时间扣掉，所以不依赖车机每秒推包。
func (b *box) applyExtAge(cfg Config, ext ExtData, age time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.s.extAgeMs = age.Milliseconds()
	b.s.tlDemo = ext.TL != nil && ext.TL.Demo
	if cfg.Features.TL {
		if t, ok := tlFromExt(ext.TL, age); ok {
			b.s.tl, b.s.tlOK = t, true
		} else {
			b.s.tlOK = false
		}
	} else {
		b.s.tlOK = false
	}
}

// extData 取回最近一次落库的 ext（给"文件没变"时的红绿灯重算用）。
func (b *box) extData() ExtData {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.ext
}

// setExtAgeMs 只更新状态里的 ext 年龄（-1 表示根本没有数据源）。
func (b *box) setExtAgeMs(ms int64) {
	b.mu.Lock()
	b.s.extAgeMs = ms
	b.mu.Unlock()
}
