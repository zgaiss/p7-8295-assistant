package main

import (
	"fmt"
	"image/color"
	"math"
)

// 动态续航显示防抖：计算值落在整数边界附近（如 73.5）时，输入微小变化会让
// 显示在 73/74 两个数之间来回反复跳。这里做滞回：原始值偏离当前显示值
// 不足 0.85km 就保持上一次显示，超过才切换。
var (
	dynShownKm  float64
	dynShownSet bool
)

func dynDisplayKm(km float64) float64 {
	rounded := math.Floor(km + 0.5)
	if !dynShownSet {
		dynShownSet = true
		dynShownKm = rounded
		return rounded
	}
	if math.Abs(km-dynShownKm) >= 0.85 {
		dynShownKm = rounded
	}
	return dynShownKm
}

// 原厂底部栏实测（1920×720，白天/夜间两张截图分别逐像素量过）：
//   标签底  只包住 "WLTP" 四个字母（不是整行）
//           夜间 x1472~1543 y674~701（72×28）rgb(50,55,63)
//           白天 x1478~1559 y676~700（82×25）rgb(195,206,222)
//   数字    x1557~1614 高24 → 字号 35
//   单位km  x1618~1644 高13 → 字号 17（无底，跟在数字后）
// 配色两套：白天浅底深字、夜间深底浅字，混用就会像"贴上去的一块砖"。
// 动态续航整行上移一行，标签在底内居中，数字左缘对齐原厂。
const (
	dynNumBaseY   = 664.0 // 数字/km 基线：与灰底框底边 664 对齐（用户要求底部边缘平齐）
	dynLabelBaseY = 659.0 // 标签基线：上下各留 7px（中文底=基线）
	dynBgX0    = 1472.0
	dynBgX1    = 1546.0 // 框右缘：实测我们 79px vs 原厂 73px，收紧 11px
	dynBgTop   = 637.0 // 基线 - 25
	dynBgBot   = 664.0 // 基线 + 2
	dynBgRad   = 4.0
	dynLabelX  = 1478.0 // 标签左缘：与原厂 "WLTP" 文字左缘严格对齐（12h=1478；24h=1548 vs 原厂1546）
	dynLabelSz = 20.0
	dynNumX    = 1555.0 // 数字左缘：drawText 有 2px 左侧留白，设 1555 渲染后才落在 1557
	dynValueSz = 33.0   // 数字：再小 1px（35→34→33），字高约 22
	dynUnitSz  = 25.0   // km：原厂宽30/高18（放大图实测），25px 渲染约 30×17
)

// paintDynRange 画「动态 XXXkm」。数据不完整时整块不画（不显示 "--"），
// 避免刚上电、能耗还没累计出来时右下角一直挂个占位。
func paintDynRange(cv *canvas, s snapshot, cfg Config, night bool) {
	// 底部显示模式：这一块交给底部数据行画，原厂续航上方不再重复显示
	if cfg.Features.DynBottom {
		return
	}
	km, ok := calcDynRange(s, cfg)
	if !ok {
		return
	}
	km = dynDisplayKm(km)
	dx := 0.0
	if cfg.Features.DynPos24 {
		dx = 70 // 24 小时制：原厂 WLTP 整块右移 70px，我们跟着走
	}
	dynDraw(cv, s, km, night, dx)
}

// dynDraw 按给定续航值绘制整块（缓存命中时也走这里）。
// dx = 24 小时制下的整体右移量（0 或 70）。
func dynDraw(cv *canvas, s snapshot, km float64, night bool, dx float64) {
	// 两套配色（原厂白天是"浅底+深字"，夜间是"深底+浅字"，不能混用）
	bgCol := color.RGBA{0x32, 0x37, 0x3F, 0xFF} // 夜间 rgb(50,55,63)
	labelCol := color.RGBA{0xA4, 0xA9, 0xB1, 0xFF} // 夜间 rgb(164,169,177)
	valCol := color.RGBA{0xC3, 0xC7, 0xCE, 0xFF}   // 夜间 rgb(195,199,206)
	if !night {
		bgCol = color.RGBA{0xC3, 0xCE, 0xDE, 0xFF}  // 白天 rgb(195,206,222)
		labelCol = color.RGBA{0x4C, 0x51, 0x5C, 0xFF} // 白天 rgb(76,81,92)
		valCol = color.RGBA{0x23, 0x28, 0x30, 0xFF}  // 白天 rgb(35,40,48)
	}
	// 24 小时制偏移细分（2026-12-10 放大图逐像素校准）：
	//   dxBg  = dx-3 → 框左缘 1542→1539，与原厂灰底框左缘严格对齐；框宽不变
	//   dxNum = dx-2 → 数字左缘 1627→1625，左移 2px
	//   标签保持 dx（不动）；km 补偿 dx-dxNum，绝对位置不动（1688）
	dxBg, dxNum := dx, dx
	if dx > 0 {
		dxBg = dx - 3
		dxNum = dx - 2
	}
	// 灰底只垫标签（原厂灰底也只盖住 "WLTP"，数字与 km 都露在黑底上）
	cv.fillRoundRect(dynBgX0+dxBg, dynBgTop, dynBgX1+dxBg, dynBgBot, dynBgRad, bgCol)
	// 标签水平居中于灰底框：仅 24 小时制需要（12h 维持原固定左缘，不动）。
	// 24h 框已用 dxBg 左移 3px，标签按该框的中心算，避免偏左 8px。
	// 12h/24h 统一按灰底框水平居中（两制式定位方式一致）
	lw := measureWith("动态", dynLabelSz, true)
	labelX := (dynBgX0+dynBgX1)/2 + dxBg - lw/2
	cv.drawText("动态", labelX, dynLabelBaseY, dynLabelSz, labelCol, 1, true)
	end := cv.drawText(fmt.Sprintf("%d", int(km+0.5)), dynNumX+dxNum, dynNumBaseY, dynValueSz, valCol, 1, true)
	cv.drawText("km", end+2, dynNumBaseY, dynUnitSz, valCol, 1, true)
}

// calcDynRange 计算动态续航(km)与数据有效性，供上方卡片和底部槽位共用。
func calcDynRange(s snapshot, cfg Config) (float64, bool) {
	// 容量优先级：自校准实测值（含衰减） > App 手填 > 80.9 兜底。
	// 自校准需要跑够一段路（SOC 掉 5%、里程 15km）才有值，之前用标称/手填。
	// 容量推算：满电 WLTP 续航 × 出厂 WLTP 工况能耗。
	//
	// 车机不提供任何电池容量接口（实测 VCU_CHARGE_BATTCAP_FLOAT、
	// VCU_DISCHARGE_BATTCAP_FLOAT 恒为 0；标准 INFO_EV_BATTERY_CAPACITY
	// 直接未实现，读回 status=-1）。所以用用户能看到的「满电续航」反推：
	//   容量(kWh) = 满电WLTP续航(km) × 16.9 / 100
	// 16.9 是 P7 的出厂 WLTP 工况能耗（80.9kWh/480km ≈ 70.8kWh/420km 都是这个值）。
	// 满电续航本身会随衰减下降，所以这样算出来的容量也自动含衰减。
	// 容量优先级：
	//  ① 自动校准实测值（行程能耗 ÷ SOC 下降，跑够 SOC 5% + 15km 才有，含真实衰减）
	//  ② 标称容量 × (1 - 损耗滑条)
	//  ③ 满电 WLTP 续航 × 16.9
	//  ④ 兜底 80.9
	const wltpKwhPer100 = 16.9
	deg := cfg.Features.BattDegrade
	if deg < 0 {
		deg = 0
	}
	if deg > 0.3 {
		deg = 0.3
	}
	cap := 0.0
	switch {
	case cfg.Features.DynAutoCal && s.dynCapOK && s.dynCap > 0:
		cap = s.dynCap
	case cfg.Features.BattKwh > 0:
		cap = cfg.Features.BattKwh * (1 - deg)
	case cfg.Features.WltpFullKm > 0:
		cap = cfg.Features.WltpFullKm * wltpKwhPer100 / 100
	default:
		cap = 480 * wltpKwhPer100 / 100
	}
	if !s.socOK || s.soc <= 0 {
		return 0, false
	}
	// 平均能耗（分母）：默认用仪表本地平均能耗；App 选「车机近百公里」且车机
	// 推来的 avg100 有效时改用它，拿不到（车机离线/长连接断/旧车机 APK）自动退回仪表值。
	avg := s.tripKwh
	avgOK := s.avgOK
	if cfg.Features.DynCar100 && s.avg100OK {
		avg = s.avg100
		avgOK = true
	}
	if !avgOK || avg <= 0.1 {
		return 0, false
	}
	// 跟随数据刷新（SOC/能耗都是 2 秒一次，SOC 1% 一格，本身就不会频繁变），
	// 不做额外节流；数据没变时算出来还是同一个值，画面也不会有可见变化。
	// 剩余电量(kWh) = SOC% × 容量；续航(km) = 电量 ÷ (kWh/100km) × 100
	kwh := s.soc / 100.0 * cap
	km := kwh / avg * 100.0
	if km <= 0 || km > 1500 { // 异常值：能耗极低时会算出离谱的几百上千公里
		return 0, false
	}
	return km, true
}

