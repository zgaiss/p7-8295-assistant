package main

// 电机瞬时功率条：左侧（或右侧镜像）窄条，OEM 素材 + 数字/单位/刻度。
//
// 版式与素材全部对齐 P7ClusterAssist renderd v0.3.139（2026-12-08 实车在跑）：
//   - assets.p7a 里的 pwr_brk_{d,n} 括号 / pwr_bar_{d,n} 渐变柱 / pwr_trk_{d,n} 槽背景，
//     均为 39×397 预乘 RGBA。已导出到 assets/pwr/*.png 并 embed。
//   - 锚点：上端 173 / 零位 427 / 下端 562；零位以上 0→+150kW，以下 0→−50kW。
//   - 绘制顺序：槽（从素材第 77 行起）→ 括号整条 → 柱（零位到值位裁剪）→ 文字。
//   - 数字与柱同源（平滑中间值 roundf），三档色：放电蓝 / 零灰 / 回充青。
//
// 数据源：仪表本地 DBus get_host_vcu_veh_pwr_disp（snapshot.pwr，250ms 快通道），不经车机往返。
// 开关：config.json Features.PwrBar。

import (
	"bytes"
	_ "embed"
	"fmt"
	"image"
	_ "image/png"
	"math"
	"sync"
	"time"

	"image/color"
)

const (
	// 与仪表原厂功率条一致：+250 / -150 kW（参考包曾改 150/-50，这里按要求同步原厂）
	pwrFSHi = 250.0
	pwrFSLo = 150.0

	// 绝对屏幕坐标（左位）。右位按 1920 镜像。
	pwrBrkX     = 85.0  // 括号左缘
	pwrAssetW   = 39.0  // 素材宽
	pwrAssetH   = 397.0 // 素材高
	pwrBrkY     = 168.0 // 素材顶（绝对 y）
	pwrTrkSkip  = 77.0  // 槽从素材第 77 行起
	pwrTop      = 173.0 // 上端锚点
	pwrZero     = 427.0 // 零位锚点
	pwrBot      = 562.0 // 下端锚点
	pwrLblX     = 85.0  // 刻度右对齐锚点
	pwrNumCX    = 51.0  // 数字中心
	pwrTopTextY = 181.0
	pwrBotTextY = 572.0
	pwrNumY     = 433.0
	pwrUnitY    = 462.0
	pwrSmoothMs = 100.0 // 比参考包 200ms 更跟手
)

var (
	pwrColDis   = color.RGBA{0x00, 0x87, 0xFD, 0xFF} // 放电
	pwrColZero  = color.RGBA{0x73, 0x7D, 0x8B, 0xFF} // 零/刻度
	pwrColRegen = color.RGBA{0x00, 0xA3, 0xEA, 0xFF} // 回充

	pwrOnce          sync.Once
	pwrBrkD, pwrBrkN image.Image
	pwrBarD, pwrBarN image.Image
	pwrTrkD, pwrTrkN image.Image
	pwrDisVal        float64
	pwrDisAt         time.Time
)

//go:embed assets/pwr/pwr_brk_d.png
var pwrBrkDBytes []byte

//go:embed assets/pwr/pwr_brk_n.png
var pwrBrkNBytes []byte

//go:embed assets/pwr/pwr_bar_d.png
var pwrBarDBytes []byte

//go:embed assets/pwr/pwr_bar_n.png
var pwrBarNBytes []byte

//go:embed assets/pwr/pwr_trk_d.png
var pwrTrkDBytes []byte

//go:embed assets/pwr/pwr_trk_n.png
var pwrTrkNBytes []byte

func pwrLoadAssets() {
	pwrOnce.Do(func() {
		dec := func(b []byte) image.Image {
			if len(b) == 0 {
				return nil
			}
			im, _, err := image.Decode(bytes.NewReader(b))
			if err != nil {
				return nil
			}
			return pwrUnpremul(im)
		}
		pwrBrkD, pwrBrkN = dec(pwrBrkDBytes), dec(pwrBrkNBytes)
		pwrBarD, pwrBarN = dec(pwrBarDBytes), dec(pwrBarNBytes)
		pwrTrkD, pwrTrkN = dec(pwrTrkDBytes), dec(pwrTrkNBytes)
	})
}

func pwrAssets(night bool) (brk, bar, trk image.Image) {
	pwrLoadAssets()
	if night {
		return pwrBrkN, pwrBarN, pwrTrkN
	}
	return pwrBrkD, pwrBarD, pwrTrkD
}

// pwrAdvance 指数平滑推进显示值。
func pwrAdvance(target float64, now time.Time) float64 {
	if target > pwrFSHi {
		target = pwrFSHi
	}
	if target < -pwrFSLo {
		target = -pwrFSLo
	}
	if pwrDisAt.IsZero() || now.Sub(pwrDisAt) > 2*time.Second {
		pwrDisVal, pwrDisAt = target, now
		return pwrDisVal
	}
	dt := now.Sub(pwrDisAt).Seconds()
	pwrDisAt = now
	a := 1 - math.Exp(-dt*1000/pwrSmoothMs)
	if a < 0 {
		a = 0
	}
	if a > 1 {
		a = 1
	}
	pwrDisVal += (target - pwrDisVal) * a
	return pwrDisVal
}

func pwrColorOf(v float64) color.RGBA {
	if v > 0.5 {
		return pwrColDis
	}
	if v < -0.5 {
		return pwrColRegen
	}
	return pwrColZero
}

// pwrYOf 功率 → 屏幕 y（参考包三段锚点，非等比）。
func pwrYOf(v float64) float64 {
	if v >= 0 {
		return pwrZero - (v/pwrFSHi)*(pwrZero-pwrTop)
	}
	return pwrZero + (-v/pwrFSLo)*(pwrBot-pwrZero)
}

// paintPwrBar 画一条功率条。right=true 按屏幕中线镜像（文字位置镜像，字本身不翻）。
func paintPwrBar(cv *canvas, val float64, right, night bool) {
	brk, bar, trk := pwrAssets(night)
	if brk == nil || bar == nil {
		return
	}
	v := pwrAdvance(val, time.Now())
	col := pwrColorOf(v)

	bx := pwrBrkX
	if right {
		bx = frameW - pwrBrkX - pwrAssetW
	}

	// ① 槽：素材从第 77 行起
	if trk != nil {
		cv.drawImgSub(trk, 0, pwrTrkSkip, pwrAssetW, pwrAssetH-pwrTrkSkip,
			bx, pwrBrkY+pwrTrkSkip, pwrAssetW, pwrAssetH-pwrTrkSkip)
	}
	// ② 括号整条
	cv.drawImgSub(brk, 0, 0, pwrAssetW, pwrAssetH, bx, pwrBrkY, pwrAssetW, pwrAssetH)

	// ③ 柱：零位到值位，按素材行裁剪
	yV := pwrYOf(v)
	iy0 := math.Floor(math.Min(pwrZero, yV))
	iy1 := math.Ceil(math.Max(pwrZero, yV))
	if iy0 < pwrBrkY {
		iy0 = pwrBrkY
	}
	if iy1 > pwrBrkY+pwrAssetH {
		iy1 = pwrBrkY + pwrAssetH
	}
	if iy1 > iy0 {
		cv.drawImgSub(bar, 0, iy0-pwrBrkY, pwrAssetW, iy1-iy0, bx, iy0, pwrAssetW, iy1-iy0)
	}

	// ④ 文字：刻度 150 / -50
	ts := fmt.Sprintf("%.0f", pwrFSHi)
	bs := fmt.Sprintf("%.0f", -pwrFSLo) // 不能用 fmtInt：它对负数返回 "--"
	if right {
		cv.drawBottom(ts, frameW-1-pwrLblX, pwrTopTextY, 22, pwrColZero, 1, false)
		cv.drawBottom(bs, frameW-1-pwrLblX, pwrBotTextY, 22, pwrColZero, 1, false)
	} else {
		cv.drawBottom(ts, pwrLblX, pwrTopTextY, 22, pwrColZero, -1, false)
		cv.drawBottom(bs, pwrLblX, pwrBotTextY, 22, pwrColZero, -1, false)
	}

	// 数字 + kw（与柱同源）。注意：不能用 fmtInt——它对负数返回 "--"，
	// 曾经导致回充（负功率）一路显示 --，这里直接按整数格式化。
	iv := math.Round(v)
	if iv == 0 {
		iv = 0 // 去 -0
	}
	vs := fmt.Sprintf("%.0f", iv)
	nx := pwrNumCX
	if right {
		nx = frameW - 1 - pwrNumCX
	}
	cv.drawBottom(vs, nx, pwrNumY, 26, col, 0, false)
	cv.drawBottom("kw", nx, pwrUnitY, 24, col, 0, false)
}

func pwrNumberText(v float64) string {
	return fmtInt(v)
}

// pwrUnpremul 把预乘存储的 RGBA 转成非预乘（image/png 解出来是 NRGBA，
// 但素材是按预乘写的，直接 draw.Over 会整体偏暗）。a=0/255 原样。
func pwrUnpremul(im image.Image) image.Image {
	nr, ok := im.(*image.NRGBA)
	if !ok {
		return im
	}
	out := image.NewNRGBA(nr.Bounds())
	copy(out.Pix, nr.Pix)
	p := out.Pix
	for i := 0; i+3 < len(p); i += 4 {
		a := p[i+3]
		if a == 0 || a == 255 {
			continue
		}
		for k := 0; k < 3; k++ {
			v := int(p[i+k]) * 255 / int(a)
			if v > 255 {
				v = 255
			}
			p[i+k] = uint8(v)
		}
	}
	return out
}
