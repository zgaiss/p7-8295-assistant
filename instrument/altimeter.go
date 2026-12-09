package main

// 海拔高度仪：屏幕右缘（或左缘镜像）竖直刻度带 + 固定读数。
//
// 逐项对齐 P7ClusterAssist renderd v0.3.139 `paint_altimeter`（alt-share_v1）：
//
//	带几何   X0=1789 X1=1897（不含）  Y0=136 Y1=642（不含）
//	轴       ALT_AXIS=1896（右位；左位镜像成 1919-1896=23），不是带中心
//	锚点     TOP=136 BOT=641 CY=388
//	灵敏度   PXPM=(641-136)/45=11.2222 px/m（可视窗口 ±22.5m）
//	刻度     每 5m 一条线；10m 整数倍为 major（长 18px、双行），其余 10px 单行，向轴内侧延伸
//	刻度数字 仅 major，15px，右缘对齐 AXIS-22，基线 y+5，|y-CY|<=38 让位，t>0.15 才画
//	读数     "m" 14px 右缘 AXIS-22；数字 30px 右缘 = unitR - m宽 - 3；基线均 CY-3
//	指示线   数字左缘-4 → 轴，y=CY / CY+1 两行（2px）
//	两端渐隐 100px smoothstep：轴 alpha*0.45、刻度*0.9、数字颜色按 t 向底色 lerp
//	无定位   三色整体灰化；有历史 → 刻度带停最后值；从未有效 → 装饰刻度线（无数字）+ "--"
//	补间     1Hz 数据 → 1000ms 线性插值
//
// 与参考包唯一差别：它用 OEM 底图同点采样做渐隐混色（g_txtBg），我们是纯前景层
// （原厂画面透出）拿不到那点颜色，故走它自己的兜底分支：夜间 lerp 到 12、白天到 230。
//
// 数据源：车机 GPS 高程 → ext.altM → IcLink 长连接（snapshot.altM/altOK）。

import (
	"fmt"
	"image/color"
	"math"
	"time"
)

const (
	// 刻度带整体离屏幕右缘留一点空隙（用户 2026-12-09：往屏幕中心方向移一点，
	// 原来轴在 1908 紧贴边缘，圆角屏会蹭到）。原值 1801/1909/1908 → 全部左移 12。
	altX0   = 1789.0
	altX1   = 1897.0 // 不含
	altY0   = 136.0
	altY1   = 642.0 // 不含
	altAxis = 1896.0
	altTop  = 136.0
	altBot  = 641.0
	altCY   = 388.0
	altFade = 100.0
	altGap  = 38.0 // 读数附近不写刻度数字的半径
)

// altPxpm 与参考包同式：(BOT-TOP)/45 = 11.2222 px/m
const altPxpm = (altBot - altTop) / 45.0

var (
	altDisp = -1.0
	altFrom float64
	altTo   float64
	altSeen = -1e9
	altLast = -1e9 // 最后有效海拔（< -1e8 = 从未有效）
	altT0   time.Time
)

// altAdvance 推进显示值（1000ms 线性补间）。
// 返回 (显示值, 有无刻度带, 是否无定位)。
func altAdvance(v float64, ok bool, now time.Time) (float64, bool, bool) {
	if !ok {
		// 无定位：冻结在最后有效值（不淡出、不隐藏）
		if altLast > -1e8 {
			altDisp, altFrom, altTo, altSeen = altLast, altLast, altLast, altLast
			return altDisp, true, true
		}
		return 0, false, true
	}
	altLast = v
	if altDisp < 0 { // 首次=直接就位，不做入场动画
		altDisp, altFrom, altTo, altSeen = v, v, v, v
		altT0 = now
		return altDisp, true, false
	}
	if math.Abs(v-altSeen) > 0.02 { // 新样本：从当前显示值起步，1000ms 走完
		altSeen, altFrom, altTo, altT0 = v, altDisp, v, now
	}
	k := float64(now.Sub(altT0)) / float64(time.Second)
	if k > 1 {
		k = 1
	}
	altDisp = altFrom + (altTo-altFrom)*k
	return altDisp, true, false
}

// altFadeT 距最近端的 smoothstep 渐变系数（0..1）。
func altFadeT(y float64) float64 {
	d := y - altTop
	if altBot-y < d {
		d = altBot - y
	}
	if d >= altFade {
		return 1
	}
	if d <= 0 {
		return 0
	}
	u := d / altFade
	return u * u * (3 - 2*u)
}

// altFadeCol 按 t 把颜色向底色 lerp（参考包无 g_txtBg 时的兜底分支）。
func altFadeCol(c color.RGBA, t float64, night bool) color.RGBA {
	if t >= 1 {
		return c
	}
	bg := 12.0
	if !night {
		bg = 230.0
	}
	mix := func(v uint8) uint8 {
		x := float64(v)*t + bg*(1-t)
		if x < 0 {
			x = 0
		}
		if x > 255 {
			x = 255
		}
		return uint8(x)
	}
	return color.RGBA{mix(c.R), mix(c.G), mix(c.B), 0xFF}
}

// paintAltimeter 画海拔带。left=true 贴左缘。
func paintAltimeter(cv *canvas, altM float64, ok bool, satN int, left bool, night bool) {
	v, haveTape, stale := altAdvance(altM, ok, time.Now())

	// 位置换算：右位原样，左位按 W-1 镜像
	X := func(xr float64) float64 {
		if left {
			return (frameW - 1) - xr
		}
		return xr
	}

	// 三套颜色：实时 / 无定位灰化
	cLbl := color.RGBA{78, 90, 102, 0xFF}
	cRead := color.RGBA{28, 40, 48, 0xFF}
	cAcc := color.RGBA{0, 135, 253, 0xFF}
	if night {
		cLbl = color.RGBA{138, 151, 160, 0xFF}
		cRead = color.RGBA{232, 240, 244, 0xFF}
	}
	if stale {
		if night {
			cLbl = color.RGBA{96, 104, 112, 0xFF}
			cRead = color.RGBA{138, 148, 158, 0xFF}
			cAcc = color.RGBA{110, 120, 130, 0xFF}
		} else {
			cLbl = color.RGBA{110, 122, 134, 0xFF}
			cRead = color.RGBA{96, 106, 116, 0xFF}
			cAcc = color.RGBA{110, 122, 134, 0xFF}
		}
	}

	// 水平线段（自动处理左右镜像后的起止顺序）
	hline := func(from, to, y float64, col color.RGBA) {
		a, b := X(from), X(to)
		if a > b {
			a, b = b, a
		}
		cv.fillRect(a, y, b+1, y+1, col)
	}
	axisCol := func(t float64) color.RGBA { return altFadeCol(cLbl, t, night) }

	if haveTape {
		// ① 刻度轴（alpha 按 0.45 渐隐）
		xa := X(altAxis)
		for y := altY0; y < altY1; y++ {
			cv.fillRect(xa, y, xa+1, y+1, altFadeCol(cLbl, altFadeT(y)*0.45, night))
		}
		// ② 刻度线 + 刻度数字（5m 步进滚动）
		m0 := math.Floor((v-47)/5) * 5
		for m := m0; m <= v+47; m += 5 {
			y := altCY + (v-m)*altPxpm
			if y < altTop-1 || y > altBot+1 {
				continue
			}
			t := altFadeT(y)
			if t <= 0 {
				continue
			}
			yi := math.Floor(y + 0.5)
			major := math.Mod(m, 10) == 0
			ln := 10.0
			if major {
				ln = 18.0
			}
			col := altFadeCol(cLbl, t*0.9, night)
			hline(altAxis-ln, altAxis, yi, col)
			if major {
				hline(altAxis-ln, altAxis, yi+1, col)
			}
			if major && t > 0.15 && math.Abs(y-altCY) > altGap {
				altTextRight(cv, fmt.Sprintf("%d", int(m)), altAxis-22, y+5, 15,
					altFadeCol(cLbl, t, night), left, X, false)
			}
		}
	} else {
		// ③ 无历史：固定装饰刻度线（无数字，不假装数据）
		xa := X(altAxis)
		for y := altY0; y < altY1; y++ {
			cv.fillRect(xa, y, xa+1, y+1, altFadeCol(cLbl, altFadeT(y)*0.45, night))
		}
		span := int((altBot-altTop)/2/altPxpm+0.5) + 6
		for m := -span; m <= span; m += 5 {
			y := altCY - float64(m)*altPxpm
			if y < altTop-1 || y > altBot+1 {
				continue
			}
			t := altFadeT(y)
			if t <= 0 {
				continue
			}
			yi := math.Floor(y + 0.5)
			major := m%10 == 0
			ln := 10.0
			if major {
				ln = 18.0
			}
			col := axisCol(t)
			hline(altAxis-ln, altAxis, yi, col)
			if major {
				hline(altAxis-ln, altAxis, yi+1, col)
			}
		}
	}

	// ④ 读数：m + 数字 + 指示线（固定中心行 CY）
	nb := "--"
	if !stale {
		nb = fmt.Sprintf("%d", int(math.Floor(v+0.5)))
	}
	unitRight := altAxis - 22
	base := altCY - 3
	unitW := measureWith("m", 14, false)
	altTextRight(cv, "m", unitRight, base, 14, cLbl, left, X, false)
	numRight := unitRight - unitW - 3
	numW := measureWith(nb, 30, true)
	altTextRight(cv, nb, numRight, base, 30, cRead, left, X, true)

	// 指示线：数字左缘-4 → 轴，两行
	a, b := X(numRight-numW-4), X(altAxis)
	if a > b {
		a, b = b, a
	}
	cv.fillRect(a, altCY, b+1, altCY+1, cAcc)
	cv.fillRect(a, altCY+1, b+1, altCY+2, cAcc)

	// ⑤ 顶部卫星数 + 小图标（贴带顶部上方，随左右镜像）
	if satN >= 0 {
		lbl := fmt.Sprintf("%d", satN)
		const iconW, iconH, gap, numPx = 32.0, 24.0, 8.0, 22.0
		numW := measureWith(lbl, numPx, false)
		total := iconW + gap + numW
		// 整块偏带右侧 15px（用户要求往右靠），右缘留 8px 不出带。
		// 中心基于带坐标算，带整体移动时自动跟随，不再写死。
		bandMid := (altX0 + altX1) / 2
		startX := bandMid + 15 - total/2
		if startX+total > altX1-7 {
			startX = altX1 - 7 - total
		}
		satBase := altTop - 12
		numMid := satBase - 0.38*numPx // 数字视觉中心 ≈ 基线 - 0.38×字号
		drawSatIcon(cv, X(startX+iconW/2), numMid, cLbl)
		altTextRight(cv, lbl, startX+iconW+gap+numW, satBase, numPx, cLbl, left, X, false)
	}
}

// drawSatIcon 26×20 的简易卫星：主体 + 左右太阳翼 + 顶部天线 + 连杆。
// 以中心点 (cx, cy) 定位，便于和数字做垂直居中对齐。
func drawSatIcon(cv *canvas, cx, cy float64, col color.RGBA) {
	const w, h = 32.0, 24.0
	x := cx - w/2
	y := cy - h/2
	r := func(a, b, c, d float64) { cv.fillRect(x+a, y+b, x+c, y+d, col) }
	r(11, 6.5, 21, 17.5)   // 主体
	r(0, 9.5, 9, 14.5)     // 左翼
	r(23, 9.5, 32, 14.5)   // 右翼
	r(14.2, 0, 17.8, 6.5)  // 天线
	r(8, 10.5, 11, 13.5)   // 左连杆
	r(21, 10.5, 24, 13.5)  // 右连杆
}

// altTextRight 以"墨迹右缘"为基准画文字；左位镜像位置，文字本身不翻转。
func altTextRight(cv *canvas, s string, inkRight, baseline, px float64, col color.RGBA,
	left bool, X func(float64) float64, bold bool) {
	if left {
		// 镜像后从左缘起画（同距），字形保持正向
		cv.drawText(s, X(inkRight), baseline, px, col, 1, bold)
		return
	}
	cv.drawText(s, inkRight, baseline, px, col, -1, bold)
}
