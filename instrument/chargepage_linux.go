//go:build linux

package main

// 依赖 box（daemon.go 中定义，仅 Linux/ARM 可用）的充电页运行时逻辑。
// 单独拆到本文件，使 chargepage.go 的纯逻辑（状态推导、排版、预览渲染）
// 能在 macOS / Windows 上编译，从而让 go test 与 render 预览在 PC 上可用。

import (
	"time"

	"github.com/godbus/dbus/v5"
)

func collectChargeLoop(c *busCtx, b *box, stop <-chan struct{}) {
	var lightN, fullN int
	statAt := time.Now()
	var lastFull time.Time
	prevOn, prevPlugged, prevDone := false, false, false
	kicked := false
	for {
		// 充电动画/充电页只在 P 档运行：非 P 档（行驶挡）不做充电采样（不跑 DBus 探针），
		// 复位去抖/让出状态，回 P 档后重新按节拍采样判定。
		if !b.parked() {
			prevOn, prevPlugged, prevDone, kicked = false, false, false, false
			b.resetChargeForPark()
			select {
			case <-stop:
				return
			case <-time.After(chgPollMS * time.Millisecond):
				continue
			}
		}
		// 事件唤醒只在下一拍生效，不打断 1 秒节拍：去抖按"轮"计数，
		// 节拍被事件压缩会让 10 轮退出保护提前失效。
		select {
		case <-chargeKick:
			kicked = true
		default:
		}
		// 每拍只读 4 个状态量；整页采集按需 + 30 秒对账。
		p := readChargeProbe(c)
		b.applyChargeProbe(p, c.lg)
		lightN++
		needFull, on, plugged, done := b.pollChargeLight(p)
		flip := on != prevOn || plugged != prevPlugged || done != prevDone
		if needFull && (kicked || flip || lastFull.IsZero() || time.Since(lastFull) >= chgFullMS*time.Millisecond) {
			b.pollChargePage(c, on)
			lastFull = time.Now()
			fullN++
		}
		kicked = false
		prevOn, prevPlugged, prevDone = on, plugged, done
		if d := time.Since(statAt); d >= 60*time.Second {
			c.lg.Printf("充电采样: 近 %ds 轻探针 %d 次、整页 %d 次", int(d/time.Second), lightN, fullN)
			lightN, fullN, statAt = 0, 0, time.Now()
		}
		select {
		case <-stop:
			return
		case <-time.After(chgPollMS * time.Millisecond):
		}
	}
}

// parked 当前是否 P 档（驻车）。充电动画/充电页只在 P 档运行；
// 挡位读不到时沿用主循环约定「按驻车处理」（park 缺省 true）。
func (b *box) parked() bool {
	s := b.snap()
	return !s.gearOK || s.gear == 4
}

// resetChargeForPark 离开 P 档时复位充电页/让出状态机：非 P 档不采样，
// 旧结论（在充电 / pageOn）不能留着——回 P 档后重新去抖判定，
// 避免「拔枪后回 P 档还误显示充电页」或「行驶中仍被充电让出」。
func (b *box) resetChargeForPark() {
	b.mu.Lock()
	b.chgOnDeb.reset()
	b.chgOnLast = false
	b.chgBlind = 0
	b.chgPrevOn = false
	b.chgS = chargeState{}
	b.s.chg.pageOn = false
	b.mu.Unlock()
}

// chgFullMS 整页对账间隔：页面活跃（充电/完成/插枪）时每 30 秒读一次全量，
// 其余数值由 PropertiesChanged 直接刷新、状态翻转立即补一次全量。
const chgFullMS = 30000

// chargeKick 事件唤醒：信号线程发现充电状态属性变化时发一个记号（多次合并成一拍），
// 采集循环不等 1 秒节拍、立刻跑一拍。
var chargeKick = make(chan struct{}, 1)

func kickCharge() {
	select {
	case chargeKick <- struct{}{}:
	default:
	}
}

// chargeOnNow 推进"充电页要不要接管"的非对称去抖（进 2 轮、出 10 轮）。
//
// 两条关键输入都读不到时：短时间保持上次结论（防 DBus 偶发超时误退视频），
// 连续 chgBlindMax 轮仍读不到则保守判为未充电（防一次误判永久卡死）。
// 结论存在 box 上，不再回读 b.s.chg.on，与渲染循环解耦。
func (b *box) chargeOnNow(p chargeProbe) bool {
	if !p.okCur && !p.okMcu {
		b.chgBlind++
		if b.chgBlind >= chgBlindMax {
			b.chgOnLast = false
			b.chgOnDeb.reset()
		}
		return b.chgOnLast
	}
	b.chgBlind = 0
	b.chgOnLast = b.chgOnDeb.step(chargeRaw(p.mcu, p.okMcu, p.gun, p.okGun, p.cur, p.okCur), chgOnUpN, chgOnDownN)
	return b.chgOnLast
}

// pollChargeLight 只读 4 个状态量的一拍：维持 on / 已插枪 / 完成判定并更新原始量。
// 返回是否需要整页采集（约 30 次读取），以及本拍的 on / 已插枪 / 完成态。
func (b *box) pollChargeLight(p chargeProbe) (needFull, on, plugged, done bool) {
	on = b.chargeOnNow(p)
	plugged = p.okGun && p.gun >= gunPlugged
	done = p.okMcu && p.mcu == mcuDone
	b.mu.Lock()
	ch := &b.s.chg
	if p.okMcu {
		ch.mcu = int(p.mcu)
	}
	if p.okGun {
		ch.gun = int(p.gun)
	}
	if p.okSt {
		ch.state = int(p.st)
	}
	ch.on = on
	active := ch.pageOn
	if !on && !active && !plugged && !done {
		// 确定空闲：清掉可能残留的接管标记，避免视频模式退不出去
		ch.pageOn = false
	}
	b.mu.Unlock()
	return on || active || plugged || done, on, plugged, done
}

// applyChargeSignal 把充电数值类信号合进快照：电流/电压/SOC 等不再等整页采集。
// 状态量与故障标志仍由采集循环统一判定（见 chargeSignalValues 注释）。
func (b *box) applyChargeSignal(sig *dbus.Signal) {
	if sig == nil || len(sig.Body) < 2 {
		return
	}
	props, ok := sig.Body[1].(map[string]dbus.Variant)
	if !ok {
		return
	}
	b.mu.Lock()
	chargeSignalValues(&b.s.chg, props)
	b.mu.Unlock()
}

func (b *box) pollChargePage(c *busCtx, on bool) {
	var ci chargeInfo
	mcu, okMcu := c.getI("get_host_mcu_charging_state")
	gun, okGun := c.getI("get_host_vcu_charge_gun_status")
	st, okSt := c.getI("get_host_echarge_status")
	cur, okCur := c.getAD("get_host_echarge_cur")
	vol, okVol := c.getAD("get_host_echarge_voltage")
	pow, okPow := c.getAD("get_host_echarge_power")
	left, okLeft := c.getI("get_host_echarge_limit_time")
	soc, okSoc := c.getI("get_host_vcu_bms_socdisp")
	rng, okRng := c.getI("get_host_vcu_dstbat_disp")
	dur, okDur := c.getI("get_host_icm_charging_duration")

	if okMcu {
		ci.mcu = int(mcu)
	}
	if okGun {
		ci.gun = int(gun)
	}
	if okSt {
		ci.state = int(st)
	}
	// getAD 返回的 double[] 不是纯数值数组，前几位可能是标志位，快充时后面还会混入峰值/限值。
	// 实测形态（2026-11-22 快充，rawCur/rawVolt 已落盘）：
	//   电压 慢充 [1, 210.8] / 快充 [2, 2, 409.1]
	//   电流 慢充 [29.5, 29.5] / 快充 [2, 2, 71.8, 471.8, 471.8]
	// 末尾的 471.8 是峰值电流，取 max 会把 71.8A 读成 471.8A、功率虚高到 193kW。
	// 慢充数组形态简单（值重复两次），取 max 恰好正确，所以之前没暴露。
	// 统一改为：跳过标志位，取第一个真实值。
	if okCur {
		ci.cur = firstRealValue(cur, 2)
	}
	if okVol {
		ci.volt = pickVolt(vol)
	}
	b.mu.Lock()
	b.s.chgRawVolt, b.s.chgRawCur, b.s.chgRawPow = vol, cur, pow
	b.mu.Unlock()
	// 电压和功率都拿不到 → 桩根本没供电（预约等待时就是这样），
	// 电流数组里那个 6 也是状态码，三栏一起清掉，页面统一显示 --。
	if ci.volt <= 0 && !(okPow && len(pow) > 0 && pow[0] > 0) {
		ci.cur = 0
	}
	if okPow && len(pow) > 0 && pow[0] > 0 {
		ci.power = pow[0]
	} else if ci.volt > 0 && ci.cur > 0 {
		ci.power = ci.volt * ci.cur / 1000.0
	}
	// 剩余时间：交付文档明确指出未充电时可能是 2555 哨兵值，另外超过 24 小时的
	// 数值不可信（原厂自己也不会显示）。这里同时挡掉，避免充电动画上出现
	// "剩余 2555 分钟" 这种荒唐读数。
	if okLeft && left > 0 && left < 1440 && left != 2555 {
		ci.leftMin = int(left)
	}
	if okSoc && soc >= 0 && soc <= 100 {
		ci.soc = int(soc)
	}
	if okRng && rng >= 0 && rng < 2000 {
		ci.rangeKm = int(rng)
	}
	if okDur && dur >= 0 && dur < 10000 {
		ci.durMin = int(dur)
	}
	// on 由本拍的轻探针统一判定（chargeOnNow）。这里只落结果——
	// 让出与充电页共用同一条规则，避免两处各写一套。
	ci.on = on
	ci.ok = okMcu || okGun || okSt

	// 车辆侧判断量（属性名来自 dbus_props.txt 的内省结果，不是猜的）
	ci.batHot = intOr(c, "get_host_vcu_bat_hot_disp")
	ci.batCold = intOr(c, "get_host_vcu_batcold_disp")
	ci.batFault = intOr(c, "get_host_vcu_batt_fault_disp")
	ci.hvCutoff = intOr(c, "get_host_vcu_hv_cutoff_disp")
	ci.ind12v = intOr(c, "get_host_vcu_ind_12v_bat")
	ci.pwLimit = intOr(c, "get_host_vcu_powerlimitation_dsp")
	ci.socLow = intOr(c, "get_host_vcu_bms_soclow_status")
	ci.chgPwLimit = intOr(c, "get_host_esocmaxchg_pwlimit")
	ci.portL = intOr(c, "get_host_bcm_l_charger_port")
	ci.portR = intOr(c, "get_host_bcm_r_charger_port")
	ci.portLFault = intOr(c, "get_host_bcm_chargeport_left_fault")
	ci.portRFault = intOr(c, "get_host_bcm_echargeport_right_fault")
	ci.apptH = intOr(c, "get_host_tbox_appoint_chg_set_hour")
	ci.apptM = intOr(c, "get_host_tbox_appoint_chg_set_min")
	// 本车仪表总线这两项恒为无效（属性存在但读不出值），改用
	// 车机 CarProperty TBOX_APPOINT_CHG_SET 经 ext 推来的时/分。
	// 预约状态以车机开关位为准：TBOX_APPOINT_CHG_SET[0]!=0 → 预约中。
	// 注意这里必须无条件给 ci.apptOn 赋值——apptValid() 现在要求它，
	// 漏了赋值就永远是 false，页面永远显示"准备中"（2026-12-09 踩过）。
	b.mu.Lock()
	eh, em, eon := b.s.extApptH, b.s.extApptM, b.s.extApptOn
	b.mu.Unlock()
	ci.apptOn = eon
	if eon && eh >= 0 && em >= 0 {
		ci.apptH, ci.apptM = eh, em
	} else if !eon {
		ci.apptH, ci.apptM = -1, -1 // 关掉预约时清残留时间
	}
	ci.voltLevel = intOr(c, "get_host_echarge_voltage_level")
	ci.batPrepMin = int(adOr(c, "get_host_ebat_prepare_time"))
	if ci.batPrepMin <= 0 {
		ci.batPrepMin = intOr(c, "get_host_ebat_prepare_time")
	}
	ci.alarmID = intOr(c, "get_host_ealarm_id")

	tm := readChgTemps(c)

	b.mu.Lock()
	prev := b.s.chg
	if ci.ok {
		// 占位值清理必须在峰值统计/状态推导之前：
		// DBus 在未充电、尤其"插枪等待桩启动"时，echarge_* 会返回固定占位
		// volt=100 / cur=100 / power=10。照单全收会把峰值写成 100A，
		// 并让 deriveState 的 cur>=0.5 误判为"充电中"，界面显示假的 100V/100A/10kW。
		// 原条件要求 gun/mcu/state 全 0，但插枪等桩时 gun=1，条件不成立。
		// 改为按数值特征识别；只要没在真正充电就清掉这组占位读数。
		placeholder := ci.volt >= 99 && ci.volt <= 101 &&
			ci.cur >= 99 && ci.cur <= 101 && ci.power >= 9 && ci.power <= 11
		idleAllZero := ci.gun == 0 && ci.mcu == 0 && ci.state == 0
		if idleAllZero || (!ci.on && placeholder) {
			ci.volt, ci.cur, ci.power = 0, 0, 0
			ci.leftMin, ci.durMin = 0, 0
		}
		// 会话峰值：新会话（刚插枪开始充）清零，充电中持续跟踪；
		// 不在充电时保留上一轮的峰值与结论，让"充电完成"页还能显示桩类型。
		// prevOn 取上一次整页采集的结论，不能用 b.s.chg.on：轻探针每拍都会更新它，
		// 用它判断新会话永远进不去，峰值与时长不会清零。
		switch {
		case ci.on && !b.chgPrevOn:
			ci.maxPower, ci.maxCur, ci.maxVolt = 0, 0, 0
			ci.sessSec = 0
			b.chgSessStart = time.Now()
		case ci.on:
			if b.chgSessStart.IsZero() {
				b.chgSessStart = time.Now()
			}
			ci.maxPower, ci.maxCur, ci.maxVolt = prev.maxPower, prev.maxCur, prev.maxVolt
			// 按真实经过时间累计：整页采集是 30 秒一次，按轮次算会把
			// 120 秒的交流桩判定拖到 1 小时。
			ci.sessSec = int(time.Since(b.chgSessStart).Seconds())
		default:
			ci.maxPower, ci.maxCur, ci.maxVolt = prev.maxPower, prev.maxCur, prev.maxVolt
			ci.sessSec = prev.sessSec
		}
		if ci.power > ci.maxPower {
			ci.maxPower = ci.power
		}
		if ci.cur > ci.maxCur {
			ci.maxCur = ci.cur
		}
		if ci.volt > ci.maxVolt {
			ci.maxVolt = ci.volt
		}
		ci.pile = derivePile(ci)
		ci.st = deriveState(ci, prev.st)
		// 完成态尚未拔枪时也要继续整屏接管：否则视频播放器退出、常规数据
		// 直接叠在原厂完成页上，既没有动画也没屏蔽数据。
		// 预约态（插枪 + 设置了预约时间）同样要接管：用户 2026-12-09 反馈
		// 「预约界面没有充电动画」——原来的条件只认 on / 完成，预约期间 pageOn=false，
		// 于是不接管、播放器不启动，屏幕停在原厂的静态预约页上。
		// 拔枪（gun 归 0）或完全空闲即退出接管。
		pluggedNow := ci.gun >= int(gunPlugged) || ci.portL != 0 || ci.portR != 0
		// 只要插着枪就接管充电页。
		// 原来只认 on / 预约 / 完成：本车预约时 mcu=6、gun=1、cur=6A，
		// chargeRaw 只认 mcu∈{1,2} 或 gun==2，于是判成"未充电"→不接管→没有动画。
		// 用 plugged 兜住能覆盖所有未标定的 MCU 枚举（预约/待机/握手/涓流等）。
		ci.pageOn = ci.on || pluggedNow
		ci.warns = deriveChargeWarns(ci, ci.st, tm)
		// 完全空闲（未插枪/未充电/状态机空闲）时连峰值和桩类型一起清，
		// 让下次插枪从干净状态开始；插枪等桩的情况上面已清瞬时占位读数，
		// 但保留上一轮峰值，供"充电完成"页继续显示桩类型。
		if idleAllZero {
			ci.sessSec = 0
			ci.maxPower, ci.maxCur, ci.maxVolt = 0, 0, 0
			ci.pile = pileUnknown
			ci.warns = nil
			b.chgSessStart = time.Time{}
		}
		b.s.chg = ci
		b.chgPrevOn = ci.on
	}
	pageOn := b.cfg.Features.ChargePage || b.cfg.Features.ChargeDebug
	b.mu.Unlock()

	// 原始值落盘：实车充一次电就能把 mcu/gun/state 的枚举对齐
	if pageOn {
		dumpChgRaw(ci, tm, vol, cur, pow)
	}
}
