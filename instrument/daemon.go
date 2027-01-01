//go:build linux

package main

// 守护进程：DBus 采集 → 布局/绘制 → 写 fb1 前景层
//
// 设计原则（安全优先）：
//   1. 没有任何有效胎压数据时整块不画，绝不显示假数据
//   2. fb1 被原厂/OTA 重置时自动重设并恢复绘制
//   3. 退出（stop 文件 / 信号）时清空自身像素并关闭 FG 层，原厂仪表立即透出
//   4. 配置文件、ext.json 都是热加载：车机端写完即生效，不需要重启进程
//   5. restart 文件 → 进程原地 exec 自己（用于升级二进制）

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/godbus/dbus/v5"
	"time"
)

const (
	fastMS  = 250  // 挡位/车速
	slowMS  = 2000 // 胎压/温度/行程/盲区（稳态；开机 90s 内未读全时自动提速到 600ms）
	frameMS = 50   // UI 渲染节拍 20fps
)

// pollScreenNight 每 500ms 采样一次原厂画面亮度，带滞回 + 去抖。
// 原厂白天浅底（中位亮度 ≈220）、夜间深底（≈20）；中间区不切换，
// 连续 3 次一致才采信，避免昼夜过渡动画/隧道进出造成来回跳。
func (b *box) pollScreenNight(fb *fbDev) (bool, int) {
	if fb == nil || fb.bg == nil {
		return false, 0
	}
	if time.Since(b.lumAt) < 500*time.Millisecond {
		return false, 0
	}
	b.lumAt = time.Now()
	prevNight, prevValid := b.lumNight, b.lumValid
	lum, ok := fb.bg.avgLum()
	if !ok { // 全黑或读不到：本次采样作废，交回上层回落
		b.lumValid = false
		b.lumCount = 0
		return prevValid, lum
	}
	var cur bool
	switch {
	case lum >= 140:
		cur = false
	case lum <= 70:
		cur = true
	default: // 过渡区：不切换、不计数
		b.lumCount = 0
		return false, lum
	}
	if cur == b.lumNight {
		if b.lumCount < 99 {
			b.lumCount++
		}
		if b.lumCount >= 3 {
			b.lumValid = true
		}
	} else {
		b.lumNight = cur
		b.lumCount = 1
	}
	changed := b.lumValid != prevValid || (b.lumValid && b.lumNight != prevNight)
	return changed, lum
}

// ---------- 充电让出 ----------

// applyChargeProbe 用一次采样推进"充电让出"状态机并落日志。
//
// 采样由 collectChargeLoop 统一做：同一次探针既喂让出状态机，也喂充电页状态机，
// 不再各自读一遍 mcu/gun/cur。总线卡住时读调用可能阻塞十几秒，所以仍放在
// 独立 goroutine，不放进 20fps 渲染循环。
func (b *box) applyChargeProbe(p chargeProbe, lg *log.Logger) {
	b.mu.Lock()
	hold, first, prevHold := b.chgS.apply(p)
	b.mu.Unlock()

	switch {
	case first:
		lg.Printf("充电探测: %s → %s", p, chgWord(hold))
	case hold && !prevHold:
		lg.Printf("充电让出: 检测到充电（%s），停止绘制，原厂充电页露出", p)
	case !hold && prevHold:
		lg.Printf("充电让出: 充电结束（%s），恢复绘制", p)
	}
}

func (b *box) chargeHold() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chgS.hold
}

// chargeRaw 充电判定原始读数（写 status.json，实车标定枚举时看它）
func (b *box) chargeRaw() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chgS.raw()
}

func (b *box) snap() snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.s
}

func (b *box) config() Config {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.cfg
}

// ---------- 采集 ----------

var corners = [4]string{"lf", "rf", "lb", "rb"} // FL FR RL RR

func collectFast(c *busCtx, b *box, stop <-chan struct{}) {
	fail := 0
	for {
		g, gok := c.getI("get_host_vcu_current_gearlev")
		sp, sok := c.getF("get_host_vcu_raw_car_speed")
		// 整车瞬时功率（kW）：仪表本地直读。只用 getF 标量——
		// 该属性另试 getAD 数组解包会让 godbus 连接堵死（实测 fatal），不要再加。
		pw, pwok := c.getF("get_host_vcu_veh_pwr_disp")
		b.mu.Lock()
		b.s.pwrOK = pwok
		if pwok && pw > -400 && pw < 400 {
			b.s.pwr = pw
			b.s.pwrSeenAt = time.Now()
		} else if time.Since(b.s.pwrSeenAt) > 3*time.Second {
			// 连续读不到就归零，不能把上一次的值一直挂在屏上——
			// 那看起来就是"车没动却显示 8kW"的假数据。
			b.s.pwr = 0
		}
		if gok {
			b.s.gear, b.s.gearOK = g, true
		}
		if sok {
			b.s.speed, b.s.speedOK = sp, true
		}
		if gok || sok {
			b.s.busOK = true
			fail = 0
		} else {
			fail++
		}
		b.mu.Unlock()
		if fail > 0 && fail%20 == 1 {
			c.lg.Printf("快通道连续失败 %d 次", fail)
		}
		if fail >= 20 {
			c.reconnect()
			fail = 0
		}
		select {
		case <-stop:
			return
		case <-time.After(fastMS * time.Millisecond):
		}
	}
}

func collectSlow(c *busCtx, b *box, stop <-chan struct{}) {
	start := time.Now()
	for {
		cfg := b.config() // 必须在 b.mu 锁外取：config() 内部会加同一把锁
		var wheels [4]wheelData
		cnt := 0
		for i, cn := range corners {
			if v, ok := c.getF("get_host_etpms_pressure_" + cn); ok && v > 0.1 && v < 5.0 {
				wheels[i].bar, wheels[i].barOK = v, true
				cnt++
			}
			if arr, ok := c.getIA("get_host_etpms_temperature_" + cn); ok && len(arr) >= 2 {
				flag, temp := arr[0], arr[len(arr)-1]
				if flag == 0 && temp > -45 && temp < 150 {
					wheels[i].temp, wheels[i].tempOK = float64(temp), true
				}
			}
		}

		cabin, cabinOK := c.getF("get_host_eac_temp_value")
		if !cabinOK || cabin < -30 || cabin > 60 {
			cabinOK = false
		}

		// 行程：host-trip-distance-time 是四个行程页的轮转快照，每页约停留 2 秒：
		//   [页号, 距离 km, 时间 min]
		//   实测 [0.0, 0.0, 25.0]      ↔ 官方左侧"自启动后 0.0 km / 25 min"
		//        [1.0, 256.2, 552.0]  ↔ 官方"上次充电后 256.2 km"
		//        [2/3, 3302.7, 5999]  ↔ 行程 A / B
		// 第 3 个元素直接就是分钟数（不是秒）。只要页号 0；这一轮没轮到就补读几次。
		var tripKm, tripMin, tripAvg float64
		var tripOK bool
		for try := 0; try < 4; try++ {
			if arr, ok := c.getAD("get_host_trip_distance_time"); ok && len(arr) >= 3 &&
				arr[0] == 0 && arr[1] >= 0 && arr[2] >= 0 {
				tripKm, tripMin = arr[1], arr[2]
				tripOK = true
				if tripMin > 0 {
					tripAvg = tripKm * 60 / tripMin
					if tripAvg < 0 || tripAvg > 300 {
						tripAvg = -1
					}
				}
				break
			}
			if try < 3 {
				time.Sleep(400 * time.Millisecond)
			}
		}
		kwh, kwhOK := c.getF("get_host_eavg_vehelcconsp")
		// SOC 本地也采一份：平时的 s.soc 只靠车机 ext 推，车机离线/长连接断
		// 时动态续航会跟着失效；仪表总线自己有 socdisp，读起来只要一次 int。
		socLoc, socLocOK := c.getI("get_host_vcu_bms_socdisp")

		// 功率已移到 collectFast（250ms）：踩松电门要跟手，2 秒慢通道会慢一拍。

		bl, _ := c.getI("get_host_eind_lbsd")
		br, _ := c.getI("get_host_eind_rbsd")

		// TSR 限速：CLUSTER 原厂限速牌。优先 espeed_limit，缺失时用 ind_trs_speed 兜底；
		// 两个都是 (iii) 结构，callVal 取第 3 项。护栏 10–200，0/异常当作无限速牌。
		lim, limOK := c.getI("get_host_espeed_limit")
		if !limOK || lim < 10 || lim > 200 {
			if trs, ok := c.getI("get_host_eind_trs_speed"); ok && trs >= 10 && trs <= 200 {
				lim, limOK = trs, true
			} else {
				limOK = false
			}
		}

		b.mu.Lock()
		b.s.spdLim, b.s.spdLimOK = int(lim), limOK
		// 车机推来的 kPa 级胎压优先。总线属性只有 0.1 bar 分辨率（四轮都显示 2.40），
		// 车机 CarProperty 的 TPMS_PRxx 是 kPa，能到 0.01 bar（2.42/2.39/2.36/2.44）。
		tpOK := false
		if !b.tpExtAt.IsZero() && time.Since(b.tpExtAt) < 120*time.Second {
			for i := 0; i < 4; i++ {
				if b.tpExt[i] >= 0.5 && b.tpExt[i] <= 5.0 {
					wheels[i].bar, wheels[i].barOK = b.tpExt[i], true
					tpOK = true
				}
			}
		}
		b.s.tpHi = tpOK
		if cnt > 0 || tpOK { // 整轮读不到就保留上一轮，别清屏
			b.s.wheels = wheels
			b.s.busOK = true
		} else {
			// 压力没有、温度可能有，仍然写入温度
			for i := 0; i < 4; i++ {
				b.s.wheels[i].temp, b.s.wheels[i].tempOK = wheels[i].temp, wheels[i].tempOK
			}
		}
		// 行程页是轮转播报的（每页约 2 秒、一圈 8 秒），这一轮没轮到页号 0 属于正常现象：
		// 必须沿用上一次的值，否则下方数据栏会周期性闪没。连续多次都没有才判为真失效。
		if tripOK {
			b.s.tripKm, b.s.tripMin, b.s.tripAvg, b.s.tripOK = tripKm, tripMin, tripAvg, true
			b.tripFail = 0
		} else {
			b.tripFail++
			if b.tripFail > 10 {
				b.s.tripOK = false
			}
		}
		// 车内温度：车机 CarProperty 推来的真实车内温度（HVAC_INNER_TEMPERATURE）优先；
		// 没有时才用仪表总线的空调"设定"温度（host-eac-temp-value）兜底。
		if b.ext.Cabin != nil && *b.ext.Cabin > -30 && *b.ext.Cabin < 80 {
			b.s.cabin, b.s.cabinOK = *b.ext.Cabin, true
			b.cabinFail = 0
		} else if cabinOK {
			b.s.cabin, b.s.cabinOK = cabin, true
			b.cabinFail = 0
		} else {
			b.cabinFail++
			if b.cabinFail > 10 {
				b.s.cabinOK = false
			}
		}
		if kwhOK && kwh >= 0 && kwh < 100 {
			b.s.tripKwh, b.s.avgOK = kwh, true
		}
		// 总线 SOC 无条件刷新：它是本车唯一稳定来源，ext 只是补充
		if socLocOK && socLoc >= 0 && socLoc <= 100 {
			b.s.soc, b.s.socOK = float64(socLoc), true
			b.s.socLocVal = float64(socLoc)
		}
		// 电池容量自校准（真实可用容量，含衰减）。
		//
		// 车机 VCU_CHARGE_BATTCAP_FLOAT / VCU_DISCHARGE_BATTCAP_FLOAT 平时都读 0，
		// 标称容量又会把衰减算丢（车主实测只剩 60 度左右，标称 80.9 会虚高 35%）。
		// 这里用「行程能耗(kWh) ÷ SOC 下降比例」反推：
		//   行程能耗 = 平均能耗(kWh/100km) × 行程里程 / 100
		// 要求 SOC 至少掉 5% 且里程 ≥ 15km，避免 1% 分辨率带来的巨大误差；
		// 结果做 0.75/0.25 低通，多次行程后收敛到真实值。
		if b.s.socOK && b.s.tripOK && b.s.tripKwh > 0.5 && b.s.tripKm > 0.5 {
			if b.s.tripKm + 0.5 < b.s.dynKmLast {
				// 行程被重置（重新上电/手动清零）→ 重新记录起点
				b.s.dynSocStart = b.s.soc
				b.s.dynKmStart = b.s.tripKm
			}
			// 哨兵用 -1；<=0 一律视为未记录（SOC 不会为 0 还在跑）
			if b.s.dynSocStart <= 0 {
				b.s.dynSocStart = b.s.soc
				b.s.dynKmStart = b.s.tripKm
			}
			// SOC 回升（充电、回温、BMS 校准跳变）→ 旧窗口的"下降量"失效，
			// 必须重开窗口，否则 drop 一直是负数、校准从此停摆。
			if b.s.soc > b.s.dynSocStart+1 {
				b.s.dynSocStart = b.s.soc
				b.s.dynKmStart = b.s.tripKm
			}
			b.s.dynKmLast = b.s.tripKm
			drop := b.s.dynSocStart - b.s.soc
			segKm := b.s.tripKm - b.s.dynKmStart // 只算本窗口跑的距离，不能用全行程
			// 车几乎没动却掉了电（停车自放电、驻车空调、BMS 修正）：
			// 这部分不是"跑出来的"，混进窗口会让容量算小。直接重开窗口。
			if drop > 2 && segKm < 2 {
				b.s.dynSocStart = b.s.soc
				b.s.dynKmStart = b.s.tripKm
				drop, segKm = 0, 0
			}
			// 车几乎没动却掉了电（停车自放电、驻车空调、BMS 修正）：
			// 这部分不是"跑出来的"，混进窗口会让容量算小。直接重开窗口。
			if drop > 2 && segKm < 2 {
				b.s.dynSocStart = b.s.soc
				b.s.dynKmStart = b.s.tripKm
				drop, segKm = 0, 0
			}
			if drop >= 5 && segKm >= 15 {
				kwh := b.s.tripKwh * segKm / 100.0
				cap := kwh / (drop / 100.0)
				if cap >= 30 && cap <= 130 {
					if b.s.dynCapOK {
						b.s.dynCap = b.s.dynCap*0.75 + cap*0.25
					} else {
						b.s.dynCap = cap
						b.s.dynCapOK = true
					}
					// 滑动窗口：算完把起点滚到当前，继续积累下一段。
					// 不滚的话一次行程只贡献一个样本，之后一直停在同一批数据上。
					b.s.dynSocStart = b.s.soc
					b.s.dynKmStart = b.s.tripKm
					// 落盘，重启后继续用（写盘频率 = 出样本频率，很低）
					saveDynCap(b.s.dynCap)
				}
			}
		}
		// 盲区默认走车机：ext.json 一到就在 watchExt(100ms) 里更新 snapshot，
		// 这里不再覆盖，避免 2 秒慢通道把实时值拖回去（这才是之前延迟大的瓶颈）。
		// 仪表 DBus 的 eind_lbsd/rbsd 只是"指示灯"，实车验证不可靠；
		// 仅当 config.json 里 bsdSrc="bus" 时才强制走仪表通道（保留可回退）。
		if cfg.BSDSrc == "bus" {
			b.s.bsdL, b.s.bsdR = bl > 0, br > 0
		}
		b.mu.Unlock()

		// 慢通道间隔：开机 90s 内若还有轮没读到压力，提速到 600ms 尽快出数（对齐 p7hud）
		iv := slowMS
		if cnt < 4 && time.Since(start) < 90*time.Second {
			iv = 600
		}
		select {
		case <-stop:
			return
		case <-time.After(time.Duration(iv) * time.Millisecond):
		}
	}
}

// watchExt 刷新车机 ext 数据源：长连接（内存）优先，ext.json 文件兜底。
//
// 两个来源的字段折算与时序规则完全一致（ext.go）：
//   - 长连接数据按"收到时刻"算年龄，超过 ext.ttlMs 就当作过期，只保留日夜；
//   - 长连接数据一旦不再新鲜（车机掉线，或 POST 失败改走 FTP 兜底），立刻回落到
//     ext.json，避免内存里那份旧数据把画面冻在原地；
//   - 从长连接切回文件时强制重读一次，否则同名 mtime 会让它认为"文件没变"。
func watchExt(b *box, stop <-chan struct{}) {
	var lastMod time.Time
	var lastSize int64
	var lastSeq uint64
	var fromLink bool
	ttl := func(cfg Config) time.Duration { return time.Duration(cfg.Ext.TTLMs) * time.Millisecond }
	for {
		cfg := b.config()
		ext, at, seq, live := linkExtSource()
		age := time.Since(at)
		if live && age <= ttl(cfg) {
			fromLink = true
			e := ext
			if seq != lastSeq { // 新的一帧：整车机字段落到 snapshot
				lastSeq = seq
				b.applyExt(cfg, e, age)
			}
			b.applyExtAge(cfg, e, age)
		} else {
			if fromLink {
				// 长连接不新鲜了：回到文件通道，并强制重读
				fromLink = false
				lastSeq = 0
				lastMod, lastSize = time.Time{}, 0
			}
			st, err := os.Stat(extPath)
			if err == nil && (st.ModTime() != lastMod || st.Size() != lastSize) {
				lastMod, lastSize = st.ModTime(), st.Size()
				ext, fage := loadExt(extPath, ttl(cfg))
				b.applyExt(cfg, ext, fage)
				b.applyExtAge(cfg, ext, fage)
			} else if err == nil {
				fage := time.Since(st.ModTime())
				b.setExtAgeMs(fage.Milliseconds())
				if fage > ttl(cfg) {
					b.expireExt(cfg)
				}
				b.applyExtAge(cfg, b.extData(), fage)
			} else {
				b.expireExt(cfg)
				b.setExtAgeMs(-1)
				b.applyExtAge(cfg, ExtData{}, 0)
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// ---------- 主循环 ----------

var lockFile *os.File

func daemonMain() {
	// 兜底：任何 panic 也会走到 defer fb.close()（其内部先 restore），
	// 这里只负责把 panic 记进日志，方便实车排障。
	defer func() {
		if r := recover(); r != nil {
			dbgLog().Printf("PANIC 已捕获（前景层已恢复）: %v\n%s", r, debug.Stack())
		}
	}()

	lg := dbgLog()
	dir := appDir()

	lf, err := os.OpenFile(dir+"/run.lock", os.O_CREATE|os.O_RDWR, 0644)
	if err == nil {
		if e := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
			fmt.Println("p7assist: another instance is running, exit")
			return
		}
		lockFile = lf
	}

	lg.Printf("=== p7assist %s start pid=%d dir=%s ===", appVersion, os.Getpid(), dir)
	os.Remove(stopPath)

	// charge.bin 内置帧包不再加载：自播兜底与调试静态图都已移除，
	// 充电页只有"车机投帧"和"本地播放器"两个来源，都没有就不接管、还原原厂。

	cfg, cfgAt, _ := loadConfig(cfgPath)
	b := &box{cfg: cfg, cfgAt: cfgAt}
	b.pop = newPopupDetector()
	livePopupGate = func() popupGate { return b.pop.gate(time.Now()) }
	lg.Printf("配置: 全局=%v mask=%d 日夜=%s zoom=%.0fkmh/%.0fms", cfg.Enabled, cfg.mask(), cfg.DayNight, cfg.Zoom.Speed, cfg.Zoom.Ms)

	// 长连接（HTTP，车机 → 仪表）：只承载运行态数据，和 bus/fb 初始化无关。
	// 必须早点起来——热升级时车机会立刻重连，晚起一会就等于白等一个重试周期。
	// 端口被占/监听失败只打日志：车机会自动退回 FTP，其余功能不受影响。
	if cfg.LinkEnabled() {
		if ls := newLinkSrv(cfg.Link.Port, func(f string, a ...any) { lg.Printf(f, a...) }); ls != nil {
			if err := ls.start(); err != nil {
				lg.Printf("长连接: 监听 :%d 失败 %v（车机退回 FTP）", cfg.Link.Port, err)
			} else {
				link = ls
				lg.Printf("长连接: 监听 %s（HTTP，车机推 ext / 收状态）", ls.addr())
			}
		}
	} else {
		lg.Printf("长连接: 配置 link.enable=false，车机走 FTP")
	}

	// 1) 先连 bus 并起采集：切 fb1 要几秒，这段时间足够把胎压拿到手
	conn, err := waitBus(lg, 5*time.Minute)
	if err != nil {
		lg.Printf("FATAL bus: %v", err)
		return
	}
	c := &busCtx{conn: conn, obj: conn.Object(busDest, dbus.ObjectPath(busPath)), lg: lg}
	lg.Printf("bus ok: %s", findBusAddress())
	if err := c.enableSignals(); err != nil {
		lg.Printf("订阅属性信号失败（退回轮询）: %v", err)
	}

	// 自校准容量：读回上次收敛值，避免每次重启都从"未校准"重跑
	b.mu.Lock()
	b.s.dynSocStart = -1 // -1 = 未记录（0 是合法 SOC，不能当哨兵）
	if v, ok := loadDynCap(); ok {
		b.s.dynCap, b.s.dynCapOK = v, true
		lg.Printf("自校准容量：载入上次实测 %.1f kWh", v)
	}
	b.mu.Unlock()

	stopc := make(chan struct{})
	defer close(stopc)
	go collectFast(c, b, stopc)
	go collectSlow(c, b, stopc)
	go watchExt(b, stopc)
	hwmapStart(dir, lg) // 释放并拉起地图硬解助手（VPU JPEG + G2D）；失败时 ecMapLoop 自动回落软件解码
	defer hwmapStop()
	startMapUiScanner(lg) // 后台扫描原厂 fb0 直通 UI 像素（缓存），主循环只做 replay
	go ecMapLoop() // 原厂地图帧源（ECluster 环形缓冲），地图整块重绘用
	go watchPopup(c, b, stopc)
	go watchCards(b, lg, stopc)
	go collectChargeLoop(c, b, stopc)
	// 导出一次 DBus 属性清单（已存在则跳过），供温度/警示类属性标定
	go dumpBusProps(c, lg, false)
	go perfLoop(b, stopc) // 仅 features.perfDebug 打开时采样（关闭不读 /proc /sys），1.5s 一次

	// 信号线程：只更新快照，渲染循环下一帧就会用上
	go func() {
		for {
			ch := c.currentSig()
			if ch == nil {
				select {
				case <-stopc:
					return
				case <-time.After(time.Second):
				}
				continue
			}
			select {
			case <-stopc:
				return
			case sig := <-ch:
				if sig == nil {
					continue
				}
				b.mu.Lock()
				applySignal(&b.s, sig, b.cfg.BSDSrc == "bus")
				b.mu.Unlock()
				b.popupSignal(sig, time.Now())
				// 电流/电压/SOC 等数值直接进快照，页面不必等整页采集。
				b.applyChargeSignal(sig)
				// 充电状态类属性变化 → 叫醒采集循环立即跑一拍，
				// 插枪/开充/充满不必等 1 秒节拍。
				if sigChargeState(sig) {
					kickCharge()
				}
			case <-time.After(5 * time.Second):
			}
		}
	}()

	// 上一次遗留的播放器（车机把仪表二进制刷回旧版时会出现孤儿进程）还在写 fb1，
	// 必须先清掉，否则两边互抢——它关了色键，我们的黑就变成不透明整层。
	killStaleVideo(lg)
	reapZombies(lg)
	reapZombies(lg)

	// 2) 切 fb1
	if err := ensureMode(dir, lg); err != nil {
		lg.Printf("FATAL mode: %v", err)
		return
	}
	fb, err := openFB()
	if err != nil {
		lg.Printf("FATAL open fb: %v", err)
		return
	}
	defer fb.close()
	if fb.w != frameW || fb.h != frameH {
		lg.Printf("FATAL fb geom %dx%d", fb.w, fb.h)
		restore(fb)
		return
	}
	setFGAttrs(fb)
	layerOn(fb)
	fb.clearAll()
	// 开层失败时不谎报「已打开」，交给主循环的 applyOn(true) 再试
	screenOnInit := !layerBlanked()
	lg.Printf("fb ok: %dx%d stride=%d", fb.w, fb.h, fb.lineLen)
	// 3) 信号处理：退出一定清像素 + 关层
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-sigc:
			lg.Printf("signal %v -> restore", s)
		case <-done:
		}
		stopVideo(lg) // 播放器还在跑就先收掉，避免它继续写 fb1
		restore(fb)
		lg.Printf("=== p7assist exit ===")
		os.Exit(0)
	}()

	cv := newCanvas()
	var prev rect
	first := true
	mapBaseOn := false
	var mapBaseSeq uint64
	var ms mapShow // 地图重绘分区行级上屏状态（见 mapshow_linux.go）
	var oemW mapOEMWatch   // 原厂 fb0 地图内容区采样（原厂画面变了而源停更 → 退出重绘）
	var mapStaleSeq uint64 // 原厂已离开该画面时拒绝的旧帧 seq（等真正新帧再进）
	screenOn := screenOnInit
	tAnim := -1.0
	lastT := time.Now()
	var lastStatus time.Time
	var lastCfgChk time.Time
	var lastGeomChk time.Time
	lastForce := -1 // charge.force 上一次的值（-1=文件不存在），只在变化时打日志
	// 待升级文件的 (size/mtime) 指纹：只有连续 upgradeHoldS 秒不变才采纳
	var upSig string
	var upSince time.Time
	// 上一次因帧包更新重启播放器的时间（防抖，见视频模式分支）
	var lastPackRestart time.Time
	frames := int64(0)

	// 屏幕层开关：关掉时清像素 + FBIOBLANK(4)，原厂画面立即透出
	applyOn := func(on bool, why string) {
		if on == screenOn {
			return
		}
		if !on {
			prev = prev.clamp()
			fb.clearBox(prev)
			fbBlank(fb, 4)
			// 画布和脏区一起清掉：下次开层必须整帧重画，不能拿旧内容补
			cv.clearAll()
			prev = rect{}
			first = true
			screenOn = false
			lg.Printf("屏幕: 关闭（%s）", why)
			return
		}
		ensureMode(dir, lg)
		if d, err := openFB(); err == nil {
			fb.closeQuiet()
			fb = d
		} else {
			lg.Printf("开层: 重开 fb1 失败 %v（沿用旧句柄）", err)
		}
		setFGAttrs(fb)
		layerOn(fb)
		fb.clearAll()
		cv.clearAll()
		prev = rect{}
		first = true
		screenOn = true
		lg.Printf("屏幕: 打开（%s）", why)
	}

	// recoverFG 强制重走 setMode 并恢复本进程的 fb1 状态。
	//
	// 为什么不能用 ensureMode：播放器退出时把 fb1 写回 240x320/1920,720 后，
	// 几何"看起来正常"，ensureMode 会直接返回，但 overlay 通道的注册已经掉了
	// —— 内存里像素是对的，屏幕上什么都不显示。只有真正重走 setmode 才会重新注册。
	recoverFG := func(why string) {
		if err := setMode(dir, lg); err != nil {
			lg.Printf("视频: %s 重设 mode 失败 %v", why, err)
			return
		}
		if d, err := openFB(); err == nil {
			fb.closeQuiet()
			fb = d
			setFGAttrs(fb)
			layerOn(fb)
			fb.clearAll()
			cv.clearAll()
			prev = rect{}
			first = true
			lg.Printf("视频: %s → fb1 已重新注册并清屏", why)
		} else {
			lg.Printf("视频: %s 重开 fb1 失败 %v", why, err)
		}
	}

	var (
		lastChargeSig uint64
		chargeActive  bool
	)
	tick := time.NewTicker(frameMS * time.Millisecond)
	defer tick.Stop()

	// 主循环节拍统计（只用于日志，不参与任何渲染决策）
	var loopN int
	var loopMax time.Duration
	var lastTickAt time.Time
	var statAt int64 // 上次打印循环统计的时刻（UnixMilli）
	// 分段耗时：draw = 界面绘制与 blit，下面再拆成清区 / 绘制 / 上屏。
	// 只有拆开才知道 270ms 的一轮到底慢在哪一段。
	var segDraw, segClear, segPaint, segBlit time.Duration
	var blitW, blitH int

	for range tick.C {
		now := time.Now()
		if !lastTickAt.IsZero() {
			if gap := now.Sub(lastTickAt); gap > loopMax {
				loopMax = gap
			}
		}
		lastTickAt = now
		loopN++

		// stop 文件
		if _, err := os.Stat(stopPath); err == nil {
			lg.Printf("stop 文件 -> 退出")
			os.Remove(stopPath)
			close(done)
			stopVideo(lg)
			restore(fb)
			lg.Printf("=== p7assist exit ===")
			return
		}
		// restartvideo 文件 -> 重启本地播放器（视频模式下的调试入口）
		//
		// 车机「上传资源」推完新帧包也会写这个文件：旧版 daemon 不会自己发现换包，
		// 没有这个信号就只能让用户先「还原」再「上传」才能换掉内存里的旧帧。
		// 新版 daemon 的 packChanged 可能已经在同一秒自己重启过一次，
		// 所以这里和换包重启共用 5 秒冷却，避免一次上传触发两次黑屏。
		if _, err := os.Stat(dir + "/restartvideo"); err == nil {
			os.Remove(dir + "/restartvideo")
			if time.Since(lastPackRestart) > 5*time.Second {
				lastPackRestart = now
				lg.Printf("视频: 收到重启请求")
				stopVideo(lg)
				recoverFG("重启播放器") // 不重注册的话新播放器写了也不显示
				videoTouched = false
			} else {
				lg.Printf("视频: 重启请求与换包重启重合，已合并为一次")
			}
		}
		// restart 文件 -> 原地 exec
		if _, err := os.Stat(restartPath); err == nil {
			os.Remove(restartPath)
			lg.Printf("restart 文件 -> 重新载入自身")
			stopVideo(lg)
			restore(fb)
			exe, _ := os.Executable()
			syscall.Exec(exe, os.Args, os.Environ())
			return
		}
		// reinit 文件 -> 强制重新初始化前景层。
		// 用在「几何、blank 都正常，进程在画，但屏幕上看不到」这种情形：原厂接管过
		// fb1 之后 overlay 通道可能不再参与合成，只有重走 setmode 才能重新注册。
		if _, err := os.Stat(reinitPath); err == nil {
			os.Remove(reinitPath)
			lg.Printf("reinit: 强制重新初始化 fb1（当前 stride=%s vsize=%s blank=%s）",
				readSys("stride"), readSys("virtual_size"), readSys("blank"))
			fbBlank(fb, 4)
			time.Sleep(400 * time.Millisecond)
			if err := setMode(dir, lg); err != nil {
				lg.Printf("reinit: setmode 失败 %v", err)
			}
			if d, err := openFB(); err == nil {
				fb.closeQuiet()
				fb = d
			} else {
				lg.Printf("reinit: 重开 fb1 失败 %v", err)
			}
			setFGAttrs(fb)
			layerOn(fb)
			fb.clearAll()
			cv.clearAll()
			prev = rect{}
			first = true
			lg.Printf("reinit: 完成 stride=%s vsize=%s blank=%s fb=%v",
				readSys("stride"), readSys("virtual_size"), readSys("blank"), listFB())
		}

		// 新二进制（车机经 FTP 推上来）-> 等写入稳定 + 校验 ELF 后热替换并 exec。
		// 不能一看到就换：传输中途的文件是个缺尾巴的半截 ELF，换上就等于把
		// 进程换成起不来的文件（2026-11-15 实车踩过，见 upgrade.go 注释）。
		if st, err := os.Stat(upgradePath); err == nil && st.Size() > 64*1024 {
			sig := fmt.Sprintf("%d/%d", st.Size(), st.ModTime().UnixNano())
			if sig != upSig {
				upSig, upSince = sig, now
				lg.Printf("待升级文件 %d 字节，等写入稳定 %ds 后再替换", st.Size(), upgradeHoldS)
			} else if upgradeStable(sig, upSig, upSince, now) {
				if !isELF(upgradePath) {
					lg.Printf("%s 不是 ELF（%d 字节），已忽略", upgradePath, st.Size())
					_ = os.Remove(upgradePath)
					upSig = ""
				} else {
					lg.Printf("发现新版本 %d 字节（已稳定 %ds），热替换并重启", st.Size(), upgradeHoldS)
					_ = os.Chmod(upgradePath, 0755)
					restore(fb)
					if exe, err := os.Executable(); err == nil {
						if err := os.Rename(upgradePath, exe); err == nil {
							syscall.Exec(exe, os.Args, os.Environ())
							return
						}
					}
					lg.Printf("热替换失败，保留旧版本运行")
				}
			}
		} else if upSig != "" {
			upSig = "" // 文件被拿走（上传方改名/删除），重置观察窗口
		}

		// 抓帧请求：写一张当前屏幕的合成图，供 PC 侧下载查看
		// （shot.req 内容为 bg 时只导原厂画面，用作预览底图）
		if _, err := os.Stat(shotReqPath); err == nil {
			onlyBg := false
			if b, err := os.ReadFile(shotReqPath); err == nil && strings.TrimSpace(string(b)) == "bg" {
				onlyBg = true
			}
			os.Remove(shotReqPath)
			out := shotPath
			if onlyBg {
				out = strings.TrimSuffix(shotPath, ".png") + "_bg.png"
			}
			if err := captureShot(fb, out, onlyBg); err != nil {
				lg.Printf("抓帧失败: %v", err)
			} else {
				lg.Printf("抓帧完成: %s", out)
			}
		}

		// 配置热加载
		if now.Sub(lastCfgChk) > 500*time.Millisecond {
			lastCfgChk = now
			if st, err := os.Stat(cfgPath); err == nil && !st.ModTime().Equal(b.cfgAt) {
				nc, at, err := loadConfig(cfgPath)
				if err != nil {
					lg.Printf("配置解析失败（可能是半截文件），沿用旧配置: %v", err)
				}
				if err == nil {
					b.mu.Lock()
					b.cfg, b.cfgAt = nc, at
					b.mu.Unlock()
					lg.Printf("配置已更新: 全局=%v mask=%d 日夜=%s zoom=%.0f/%.0f", nc.Enabled, nc.mask(), nc.DayNight, nc.Zoom.Speed, nc.Zoom.Ms)
				}
			}
		}
		cfg2 := b.config()

		// 视频模式：充电页整屏交给仪表本地播放器（p7videoplay 读 charge.pack 播动画，
		// 本进程只负责每秒刷一次文字层 JPEG）。见 videoplay.go / chgoverlay.go。
		//
		// 必须在本轮任何 fb1 操作之前定性——包括下面的几何自愈、applyOn、blit，
		// 否则会把播放器刚设好的 fb1 mode / 层状态顶掉，两边互相打断。
		bs := b.snap()
		// 充电动画/充电页只在 P 档（驻车）运行：挂 D/N/S 等行驶挡不播视频、不画充电页、
		// 不采帧；挡位读不到时沿用主循环约定「按驻车处理」（park 缺省 true）。
		parkNow := !bs.gearOK || bs.gear == 4
		// 视频模式的进入条件：P 档 且（真充电，或用户主动打开「充电页调试」）。
		// 调试必须走视频——当前实现就是本地播放器播 charge.pack，调试静态页没有意义
		// （用户 2026-11-19 明确指出）。文字层由 chargeView 提供，调试时会用演示数据。
		chgOnNow := parkNow && ((cfg2.Features.ChargePage && bs.chg.pageOn) || cfg2.Features.ChargeDebug)
		gearHiddenNow := bs.gearOK && bs.gear == 3
		wantVideo := cfg2.Enabled && chgOnNow && !gearHiddenNow && videoUsable(dir)
		// 会话状态机（Issue #7）：进入要满足冷却，退出立即生效但设 5s 冷却。
		// 这样 chg.on 抖动时不会反复退出重进（每次退出近 6s 阻塞 + 黑闪）。
		// 唯一合法退出原因是拔枪/停充/挂 R 挡/资源消失——都已体现在 wantVideo。
		switch {
		case !videoOn && wantVideo && now.After(videoCoolUntil):
			videoOn = true
		case videoOn && !wantVideo:
			videoOn = false
			videoCoolUntil = now.Add(5 * time.Second)
		}
		videoMode := videoOn
		if videoMode {
			// 三种情况都要重启播放器：换了帧包 / 改了帧率 / 改了写屏方式。
			// 播放器只在启动时读一次包和参数，不重启就一直按旧的跑。
			// 重启会黑屏约 4~6 秒（播放器 prime 要重走 setmode），所以加 5 秒冷却防抖。
			wantRestart, whyRestart := false, ""
			if packChanged(dir) {
				wantRestart, whyRestart = true, "帧包已更新("+packSig(dir)+")"
			} else if tuneChanged(dir) {
				wantRestart, whyRestart = true, "播放参数已改("+videoTuneNow(dir)+")"
			}
			if wantRestart && now.Sub(lastPackRestart) > 5*time.Second {
				lastPackRestart = now
				lg.Printf("视频: %s，重启播放器加载新设置", whyRestart)
				stopVideo(lg)
				startVideo(dir, lg)
				videoTouched = true
			}
			startVideo(dir, lg)
			videoTouched = true
			if overlayDue() {
				if err := writeChargeOverlay(dir, cfg2, bs, tAnim); err != nil {
					lg.Printf("文字层生成失败: %v", err)
				}
			}
		} else if videoTouched || videoRunning() {
			// 退出视频模式。注意触发条件用 videoTouched 而不是 videoRunning：
			// 播放器被外部 kill（升级、调试、崩溃）时 videoCmd 已经是 nil，
			// 但它已经把 fb1 的色键关掉了，不重置的话我们的黑会变成不透明整层，
			// 直接把原厂仪表盖成一片黑（踩过一次）。
			stopVideo(lg)
			recoverFG("退出视频模式") // 同时重开色键（纯黑=透明）
			videoTouched = false
			// 画面被播放器改过，签名作废，下一帧必须整帧重绘
			lastChargeSig = 0
			chargeActive = false
			lg.Printf("视频: 已退出视频模式，fb1 重新初始化完成")
		}

		// 充电让出：车在充电时停止绘制，画面整块交还原厂充电页；充电结束/拔枪后自动恢复。
		// 判定来自仪表本地 DBus（charge.go），charge.force 只用于调试与应急强制。
		if f := readChargeForce(dir); f != lastForce {
			switch f {
			case 1:
				lg.Printf("充电让出: charge.force=1 强制让出（停止绘制）")
			case 0:
				lg.Printf("充电让出: charge.force=0 强制不让出（继续绘制）")
			default:
				lg.Printf("充电让出: charge.force 已移除，按车况判断")
			}
			lastForce = f
		}
		// chgDet 是"车在充电"的原始判定；hold 是"要不要把屏幕让给原厂充电页"。
		// 开了充电页之后必须 hold=false，否则会被自己让出屏幕，永远画不出来。
		chgDet := b.chargeHold()
		hold := resolveHold(cfg2, chgDet, lastForce)
		if cfg2.Features.ChargePage || cfg2.Features.ChargeDebug {
			hold = false
		}
		if !parkNow {
			// 非 P 档不让出屏幕：原厂充电页只在驻车充电时出现，行驶中让出没有意义。
			hold = false
		}

		// fb1 被重置 / 被原厂挪走 / 层被关掉时自动恢复。
		// 充电让出期间绝不能碰：原厂会把 fb1 切到它自己的尺寸，这时再 ensureMode
		// 等于把原厂充电页顶掉，而且两边会互相抢模式。
		if !hold && !videoMode && now.Sub(lastGeomChk) > 2*time.Second {
			lastGeomChk = now
			switch {
			case !fbGeomOK():
				// 尺寸/缓冲被改：必须重走 setmode（慢，会阻塞十几秒，但这种情况很少）
				lg.Printf("fb1 几何异常(stride=%s vsize=%s)，重新设置",
					readSys("stride"), readSys("virtual_size"))
				ensureMode(dir, lg)
				if d, err := openFB(); err == nil {
					fb.closeQuiet()
					fb = d
					setFGAttrs(fb)
					layerOn(fb)
					fb.clearAll()
					cv.clearAll()
					prev = rect{}
					first = true
				} else {
					lg.Printf("fb1 重开失败: %v（沿用旧句柄）", err)
				}
			case screenOn && layerBlanked():
				// 几何正常、只是层被别人关了：重新开层 + 整帧重画，不动 setmode
				lg.Printf("前景层被关(blank=%s)，重新打开", readSys("blank"))
				layerOn(fb)
				fb.clearAll()
				cv.clearAll()
				prev = rect{}
				first = true
			}
		}

		// 视频模式下显式不碰 fb1（Issue #7 ③）：播放器已接管整层，
		// 这里一旦执行 applyOn 的关层分支就会 clearBox + fbBlank，把播放器画面抹掉。
		// 之前靠 hold=false 让 applyOn 恰好早退是巧合，不是约束。
		// 注意不能写成 applyOn(cfg2.Enabled && !hold && !videoMode, ...)——
		// 那样反而会在进入播放时触发关层分支，播放器就没有层可写了。
		if !videoMode {
			applyOn(cfg2.Enabled && !hold, screenWhy(cfg2.Enabled, hold))
		}

		// 状态 2s 一次：有车机长连接就只推内存，没有才落盘 status.json
		if now.Sub(lastStatus) > 2*time.Second {
			lastStatus = now
			chgRaw := b.chargeRaw() // 必须在 b.mu 之外取（chargeRaw 自己会加锁）
			b.mu.Lock()
			b.s.frames = frames
			if b.pop != nil {
				b.s.pop = b.pop.gate(now)
			}
			writeStatus(b.s, cfg2, screenOn, chgDet, chgRaw)
			b.mu.Unlock()
		}

		// 视频模式：动画和文字都由播放器那侧合成，本进程这一轮完全不碰 fb1
		if videoMode {
			ecMapActive.Store(false) // 播放器接管整屏：地图工厂停解码
			ecMapCur.Store(nil)
			ecMapDropQueue()
			drawn = drawnState{} // 没画任何浮动卡，别让 status 报上一帧的旧值
			if mapBaseOn { // 播放器整屏接管：地图底图状态退出，退出视频模式后重铺
				mapBaseOn = false
				fb.setMapBase(rect{}, nil)
			}
			// ⑦ 缩放动画时钟即便在视频模式也要推进（Issue #7）：
			// tAnim 供文字层 overlay 的警示条轮播使用；原实现把它放在本 continue
			// 之后，导致播放期间 tAnim 冻结、警示条不转。这里单独推进它。
			vs := b.snap()
			vtarget := 0.0
			if vs.speedOK && vs.speed >= cfg2.Zoom.Speed {
				vtarget = 1.0
			}
			vdt := float64(now.Sub(lastT)) / float64(time.Millisecond)
			lastT = now
			tAnim = stepT(tAnim, vtarget, vdt, cfg2.Zoom.Ms)
			continue
		}

		// 充电中 / 全局关闭：都不画，保持原厂画面
		if !cfg2.Enabled || hold {
			ecMapActive.Store(false) // 关层/充电让出：地图工厂停解码
			ecMapCur.Store(nil)
			ecMapDropQueue()
			drawn = drawnState{}
			if mapBaseOn { // 关层/充电让出：清掉地图底图状态，恢复时按新帧重铺
				mapBaseOn = false
				fb.setMapBase(rect{}, nil)
			}
			continue
		}

		b.mu.Lock()
		s := b.s
		if b.pop != nil {
			s.pop = b.pop.gate(now)
		}
		ext := b.ext
		b.mu.Unlock()

		if changed, lum := b.pollScreenNight(fb); changed {
			if b.lumValid {
				if b.lumNight {
					lg.Printf("昼夜采样: 原厂画面亮度=%d → 夜间", lum)
				} else {
					lg.Printf("昼夜采样: 原厂画面亮度=%d → 白天", lum)
				}
			} else {
				lg.Printf("昼夜采样失效(亮度=%d)，回落车机/时间", lum)
			}
		}
		night := resolveNight(cfg2, ext, b.lumNight, b.lumValid)

		// 挡位 -> 布局
		park := true
		if s.gearOK {
			park = s.gear == 4
		}
		// 倒挡(R=3)沿用原厂行为：整块隐藏
		hidden := s.gearOK && s.gear == 3

		target := 0.0
		if s.speedOK && s.speed >= cfg2.Zoom.Speed {
			target = 1.0
		}
		dt := float64(now.Sub(lastT)) / float64(time.Millisecond)
		lastT = now
		tAnim = stepT(tAnim, target, dt, cfg2.Zoom.Ms)

		// 收车机投过来的充电动画帧（一个 stat 的开销；有变化才解码）；只在 P 档。
		if park && ((cfg2.Features.ChargePage && s.chg.pageOn) || cfg2.Features.ChargeDebug) {
			pollChgFrame(dir)
		}

		// 充电页：画面没变就整帧跳过。
		// 仪表全屏重绘一次要 300~450ms，如果被 30fps 的 ticker 一直拖着画，
		// 整个界面（数字、警示）都会跟着卡；改成"有新帧/数据变了才重绘"之后，
		// 空闲时几乎不占 CPU，观感才正常。
		if !hidden && park && ((cfg2.Features.ChargePage && s.chg.pageOn) || cfg2.Features.ChargeDebug) {
			sig := chargeDrawSig(cfg2, s, tAnim)
			if chargeActive && sig == lastChargeSig {
				continue
			}
			lastChargeSig, chargeActive = sig, true
		} else if chargeActive {
			chargeActive = false
		}
		tDraw0 := time.Now()

		// 每 3 秒打一次实测节拍，用来判断一轮渲染慢在哪一段。
		if now.UnixMilli()-statAt >= 3000 {
			statAt = now.UnixMilli()
			fps := float64(loopN) / 3
			lg.Printf("循环 %.1ffps 最长 %dms | draw %dms (清 %d 画 %d 上屏 %d [%d×%d])",
				fps, loopMax.Milliseconds(), segDraw.Milliseconds(),
				segClear.Milliseconds(), segPaint.Milliseconds(), segBlit.Milliseconds(), blitW, blitH)
			perfSetFrame(fps, loopMax.Milliseconds(), segDraw.Milliseconds(),
				segPaint.Milliseconds(), segBlit.Milliseconds())
			loopN = 0
			loopMax = 0
		}

		// 清上一帧真正画过的 tile 区域（不再清整个 bbox，省显存写）
		tD0 := time.Now()
		cv.beginFrame()
		// 歌词卡片要按原厂底图取色，这里把 fb0 句柄挂上（fb 可能被重开过，每帧赋值）
		cv.bg = fb.bg
		tD1 := time.Now()

		drawn := false
		chargeFull := false
		if !hidden {
			// 充电页是整屏不透明画面：标记出来，上屏走整块写快路径
			chargeFull = park && ((cfg2.Features.ChargePage && s.chg.pageOn) || cfg2.Features.ChargeDebug)
			paintFrame(cv, cfg2, s, park, tAnim, night)
			drawn = !cv.dirty.empty()
		}
		nd := cv.dirty.clamp()
		tD2 := time.Now()

		// ---- 地图卡片整块重绘：右侧整块（顶到顶、底到底、右到边） ----
		// 原厂切卡流程（菜单开着/刚按切卡键）也要计入避让：菜单期 persist.hmi.* 还是旧值，
		// 只看属性会把地图一直盖在原厂菜单上。
		if b.pop != nil {
			cardBusyNow.Store(b.pop.cardSwitchBusy(now))
		} else {
			cardBusyNow.Store(false)
		}
		// 成品帧工厂开关：只有真要显示地图时才让它解码（以前不管开没开都一直在解）。
		wanted := !hidden && !chargeFull && mapRedrawWanted(cfg2, s)
		if !wanted {
			ecMapActive.Store(false)
			ecMapCur.Store(nil)
			ecMapDropQueue()
		} else {
			ecMapActive.Store(true)
		}
		if mapBaseOn && fb.mapPix == nil { // fb 被重开后映射丢了，下一帧重挂
			mapBaseOn = false
			ms.reset()
		}
		// 原厂 fb0 地图内容区是否变了（比如退出导航后原厂画面已变）；
		// 源 ECluster 停更时用于退出重绘、把画面让回原厂当前内容。
		oemChg := false
		if wanted && mapBaseOn && fb != nil {
			oemChg = oemW.changed(fb.bg)
		}
		latest := ecMapLatest()
		mapOn := wanted && !cardBusy() && latest != nil && latest.seq != mapStaleSeq
		mapNewFrame := false
		mapCleared := false
		mapRefresh := false
		if mapOn {
			// 从成品帧队列取一帧：刚打开地图立即取，之后按 mapQueueDelay 节流
			if fr := ecMapPop(!mapBaseOn); fr != nil && (!mapBaseOn || fr.seq != mapBaseSeq) {
				if !mapBaseOn {
					ms.reset()
				}
				mapBaseOn = true
				mapBaseSeq = fr.seq
				mapStaleSeq = 0
				fb.setMapBase(mapDstRect(), fr.pix)
				mapNewFrame = true
			} else if mapBaseOn && oemChg && time.Now().UnixMilli()-ecMapLastAt.Load() > 1200 {
				// 原厂画面已变、ECluster 源 1.2s 没有新帧跟上：原厂已离开这张地图画面
				// （例如退出导航后原厂换了画面，ECluster 还在重复写旧帧）。记下当前
				// seq 并退出重绘、透出原厂当前画面；等真正的新帧到了再进。
				mapStaleSeq = latest.seq
				mapOn = false
			} else if mapBaseOn && oemChg {
				// 原厂变了但源仍在更新：只重刷地图区（羽化与直通 UI 都按最新 fb0 算）
				mapRefresh = true
			}
		}
		if !mapOn && mapBaseOn {
			mapBaseOn = false
			fb.setMapBase(rect{}, nil)
			mapCleared = true
		}

		needBlit := !first && (!prev.empty() || !nd.empty() || mapNewFrame || mapCleared || mapRefresh)
		if drawn || needBlit {
			boxBlit := prev.union(nd).clamp()
			if mapNewFrame || mapCleared || mapRefresh {
				boxBlit = boxBlit.union(mapDstRect()).clamp()
			}
			if chargeFull {
				fb.blitOpaqueFull(cv)
			} else if !boxBlit.empty() || mapNewFrame {
				blitW = int(boxBlit.x1 - boxBlit.x0)
				blitH = int(boxBlit.y1 - boxBlit.y0)
				if first {
					ms.reset()
				}
				switch {
				case mapCleared:
					// 关闭地图/回退原厂：地图区整块重刷成透明 + 当前 UI（forceMap），左半屏按差异补
					ms.blitDiff(fb, cv, boxBlit, true)
				case mapBaseOn:
					if mapNewFrame || mapRefresh {
						// 整块按行写入（含实时羽化与当前 UI）
						ms.blitFresh(fb, cv, nd)
					}
					// 左半屏 / 地图区 UI 变更按分区行级差异补
					ms.blitDiff(fb, cv, boxBlit, false)
				default:
					// 未开地图：也走分区行级差异（只比较/重刷本帧 tile 脏区），不再整块 blit 全屏 bbox
					ms.blitDiff(fb, cv, boxBlit, false)
				}
			}
		}
		tD3 := time.Now()
		cv.commitFrame()
		first = false
		prev = nd
		if drawn {
			frames++
		}
		// 分拆 draw 段：清区 / 绘制 / 上屏。空闲实测 draw 就要 210~300ms，
		// 必须知道是哪一截，否则没法判断优化空间在哪里。
		segClear = tD1.Sub(tD0)
		segPaint = tD2.Sub(tD1)
		segBlit = tD3.Sub(tD2)
		segDraw = time.Since(tDraw0)
	}
}

func isELF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var h [4]byte
	if _, err := f.Read(h[:]); err != nil {
		return false
	}
	return h[0] == 0x7f && h[1] == 'E' && h[2] == 'L' && h[3] == 'F'
}

// writeStatus 组装一帧状态：有车机长连接就只走内存，没有才落盘 status.json。
//
// 为什么这样分：status.json 原来固定每 2 秒写一次，一天约 4.3 万次 tmp 写入 +
// rename，是 eMMC 上最大的一笔定时写入；而它唯一的读者就是车机 App。
// 长连接在线的那些时间点，文件根本没人读，没必要写。断开后下一拍（≤2 秒）
// 就会恢复写盘，FTP 兜底（旧 APK、诊断脚本）看到的仍是新鲜文件。
// lastStatusFile status.json 上次落盘时刻（长连接在线时的低频兜底）
var lastStatusFile time.Time

func writeStatus(s snapshot, cfg Config, screenOn bool, charging bool, chgRaw string) {
	doc := buildStatus(s, cfg, screenOn, charging, chgRaw)
	if link != nil && link.publishStatus(doc) {
		// 长连接在线时正常只推内存（省 eMMC），但每 10 秒留一份磁盘快照。
		// 否则充电让出/视频模式下 FTP 读到的 status.json 会停在很久以前
		// （2026-12-09 排查预约充电时就被这个坑住：文件停在 12 分钟前，
		// 采集到的全是旧值，误以为 daemon 没在更新）。
		if time.Since(lastStatusFile) > 10*time.Second {
			lastStatusFile = time.Now()
			_ = saveJSON(statusPath, doc)
		}
		return
	}
	_ = saveJSON(statusPath, doc)
}
