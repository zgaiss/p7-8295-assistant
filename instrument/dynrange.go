package main

import (
	"fmt"
	"image/color"
)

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
	dynLabelSz = 20.0   // "动态" 在标签底内居中
	dynNumX    = 1555.0 // 数字左缘：drawText 有 2px 左侧留白，设 1555 渲染后才落在 1557
	dynValueSz = 35.0   // 数字：原厂字高 24
	dynUnitSz  = 25.0   // km：原厂宽30/高18（放大图实测），25px 渲染约 30×17
)

// paintDynRange 画「动态 XXXkm」。数据不完整时整块不画（不显示 "--"），
// 避免刚上电、能耗还没累计出来时右下角一直挂个占位。
func paintDynRange(cv *canvas, s snapshot, cfg Config, night bool) {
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
	if !s.socOK || !s.avgOK || s.soc <= 0 || s.tripKwh <= 0.1 {
		return
	}
	// 跟随数据刷新（SOC/能耗都是 2 秒一次，SOC 1% 一格，本身就不会频繁变），
	// 不做额外节流；数据没变时算出来还是同一个值，画面也不会有可见变化。
	// 剩余电量(kWh) = SOC% × 容量；续航(km) = 电量 ÷ (kWh/100km) × 100
	kwh := s.soc / 100.0 * cap
	km := kwh / s.tripKwh * 100.0
	if km <= 0 || km > 1500 { // 异常值不画：能耗极低时会算出离谱的几百上千公里
		return
	}
	dynDraw(cv, s, km, night)
}

// dynDraw 按给定续航值绘制整块（缓存命中时也走这里）
func dynDraw(cv *canvas, s snapshot, km float64, night bool) {
	// 两套配色（原厂白天是"浅底+深字"，夜间是"深底+浅字"，不能混用）
	bgCol := color.RGBA{0x32, 0x37, 0x3F, 0xFF} // 夜间 rgb(50,55,63)
	labelCol := color.RGBA{0xA4, 0xA9, 0xB1, 0xFF} // 夜间 rgb(164,169,177)
	valCol := color.RGBA{0xC3, 0xC7, 0xCE, 0xFF}   // 夜间 rgb(195,199,206)
	if !night {
		bgCol = color.RGBA{0xC3, 0xCE, 0xDE, 0xFF}  // 白天 rgb(195,206,222)
		labelCol = color.RGBA{0x4C, 0x51, 0x5C, 0xFF} // 白天 rgb(76,81,92)
		valCol = color.RGBA{0x23, 0x28, 0x30, 0xFF}  // 白天 rgb(35,40,48)
	}
	// 灰底只垫标签（原厂灰底也只盖住 "WLTP"，数字与 km 都露在黑底上）
	cv.fillRoundRect(dynBgX0, dynBgTop, dynBgX1, dynBgBot, dynBgRad, bgCol)
	// 标签在底内居中（底只包标签，不会与数字重叠）
	lw := measureWith("动态", dynLabelSz, false)
	cv.drawText("动态", (dynBgX0+dynBgX1)/2-lw/2, dynLabelBaseY, dynLabelSz, labelCol, 1, true)
	// 数字固定从原厂 "250" 的左缘开始，位数变化不会带动位置
	// 原厂数字笔画明显比常规字重粗（对比图里 247 比常规渲染粗一圈），必须加粗
	end := cv.drawText(fmt.Sprintf("%d", int(km+0.5)), dynNumX, dynNumBaseY, dynValueSz, valCol, 1, true)
	// 原厂 km 紧贴数字（间隙仅 1px），不能用 +3 留白
	cv.drawText("km", end+1, dynNumBaseY, dynUnitSz, valCol, 1, true)
}
