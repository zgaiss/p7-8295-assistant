//go:build linux

package main

// 地图重绘开启时的上屏快路径（语义与 fb.blit 一致）。
//
// 地图帧由后台「帧工厂」产出（mapFrame.pix 是 685×720 的 565 地图底），这里做：
//   1) 按行把地图帧拷进行缓冲（纯 memcpy 级）；
//   2) 对左缘羽化带实时按当前 fb0 混色（featherRow，见下）；
//   3) 只对画布 a>0 的 UI 像素做覆盖写入（半透明像素与行内地图底混色）；
//   4) 每行拼好后一次性 copy 进 fb1——不会出现「底已写、UI 未盖」的中间态
//      （2027-01-01 实车踩过：分两遍直接写 fb1 会造成细微横线样闪）。
//
// 左缘羽化：输出 = 地图色×k + fb0 同坐标色×(1-k)，k 是 smoothstep 0→255。
// 2.25.32 起改为「单纯透明羽化」：不再把地图色与 fb0 像素混色（沉浸式融色），
// 而是在羽化带内按 k 比例用 4×4 Bayer 抖动写透明色键 0——透明像素直接透出
// 底下原厂 fb0 当前画面（无需读 fb0 算混色，画面也更干净）。

var mapZeroBuf []byte

// mapRowBuf 行合成缓冲：每行先在内存里把「底 + UI」拼完，再一次性 copy 进 fb1。
var mapRowBuf []byte

func (d *fbDev) blitWithMap(cv *canvas, b rect) {
	b = b.clamp()
	if b.empty() {
		return
	}
	x0, x1 := int(b.x0), int(b.x1)
	y0, y1 := int(b.y0), int(b.y1)
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > d.w {
		x1 = d.w
	}
	if y1 > d.h {
		y1 = d.h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}
	img := cv.img
	dx := img.Bounds().Dx()
	mpix := d.mapPix
	mx0, my0, mx1, my1 := int(d.mapR.x0), int(d.mapR.y0), int(d.mapR.x1), int(d.mapR.y1)
	mw := mx1 - mx0
	rowW := (x1 - x0) * 2
	if cap(mapZeroBuf) < rowW {
		mapZeroBuf = make([]byte, rowW)
	}
	zeros := mapZeroBuf[:rowW]
	for i := range zeros {
		zeros[i] = 0
	}
	if cap(mapRowBuf) < rowW {
		mapRowBuf = make([]byte, rowW)
	}
	for y := y0; y < y1; y++ {
		row := d.mem[y*d.lineLen:]
		tmp := mapRowBuf[:rowW]
		// ---- 1) 铺底（写进行缓冲，不直接动 fb1）----
		var mrow []byte
		if mpix != nil && y >= my0 && y < my1 && mw > 0 {
			off := (y - my0) * mw * 2
			if off >= 0 && off+mw*2 <= len(mpix) {
				mrow = mpix[off:]
			}
		}
		if mrow == nil {
			copy(tmp, zeros)
		} else {
			// 左段 [x0, min(x1,mx0)) 透明
			if x0 < mx0 {
				n := mx0 - x0
				if n > x1-x0 {
					n = x1 - x0
				}
				if n > 0 {
					copy(tmp[:n*2], zeros[:n*2])
				}
			}
			// 中段 [cs, ce) 地图（成品帧已含左缘羽化，直接拷）
			cs := x0
			if cs < mx0 {
				cs = mx0
			}
			ce := x1
			if ce > mx1 {
				ce = mx1
			}
			if cs < ce {
				copy(tmp[(cs-x0)*2:(ce-x0)*2], mrow[(cs-mx0)*2:(ce-mx0)*2])
			}
			// 右段 [max(x0,mx1), x1) 透明
			if x1 > mx1 {
				rs := mx1
				if rs < x0 {
					rs = x0
				}
				if rs < x1 {
					copy(tmp[(rs-x0)*2:(x1-x0)*2], zeros[(rs-x0)*2:(x1-x0)*2])
				}
			}
			// 左缘羽化带：按当前 fb0 实时混色（不烘进帧）
			d.featherRow(tmp, y, x0, x1)
		}
		// ---- 2) 画布 UI 像素覆盖（a>0），同样写进行缓冲 ----
		o := (y*dx + x0) * 4
		p := 0
		for x := x0; x < x1; x++ {
			a := img.Pix[o+3]
			if a != 0 {
				r, g, bl := img.Pix[o], img.Pix[o+1], img.Pix[o+2]
				if a < 0xff {
					r = byte(int(r) * 255 / int(a))
					g = byte(int(g) * 255 / int(a))
					bl = byte(int(bl) * 255 / int(a))
					if mrow != nil && x >= mx0 && x < mx1 {
						mv := uint16(tmp[p]) | uint16(tmp[p+1])<<8
						r = mix8(exp5[(mv>>11)&0x1F], r, a)
						g = mix8(exp6[(mv>>5)&0x3F], g, a)
						bl = mix8(exp5[mv&0x1F], bl, a)
					} else if br, bgc, bb, ok := d.bg.at(x, y); ok {
						r = mix8(br, r, a)
						g = mix8(bgc, g, a)
						bl = mix8(bb, bl, a)
					}
				}
				v := pack565(r, g, bl)
				tmp[p] = byte(v)
				tmp[p+1] = byte(v >> 8)
			}
			o += 4
			p += 2
		}
		// 整行拼好后一次性写进 fb1：不存在「底已写、UI 未盖」的中间态
		copy(row[x0*2:], tmp)
	}
}

// blitMapReady 新地图成品帧上屏：按行把预合成的成品地图帧贴进 fb1 地图区，
// 并把当前画布 UI（限制在 nd 上屏脏区内）直接合进同一行缓冲，一次写入 fb1。
//
// 这是「成品帧工厂 + 上屏纯贴图」的主路径：不做羽化、不扫整屏 alpha，
// 每行一次 memcpy 底 + 只在 nd 范围内覆盖 UI。
// 从 mapSplitX 起算（含地图左缘前的 1 列 x=1234，该列不属于地图，写透明/叠 UI）。
func (d *fbDev) blitMapReady(cv *canvas, nd rect) {
	if d == nil || d.mapPix == nil {
		return
	}
	mx0, my0, mx1, my1 := int(d.mapR.x0), int(d.mapR.y0), int(d.mapR.x1), int(d.mapR.y1)
	x0 := mx0
	if x0 > mapSplitX {
		x0 = mapSplitX
	}
	x1 := mx1
	if x0 < 0 {
		x0 = 0
	}
	if x1 > d.w {
		x1 = d.w
	}
	y0, y1 := my0, my1
	if y0 < 0 {
		y0 = 0
	}
	if y1 > d.h {
		y1 = d.h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}
	rw := mx1 - mx0
	if rw <= 0 {
		return
	}
	rowW := (x1 - x0) * 2
	if cap(mapRowBuf) < rowW {
		mapRowBuf = make([]byte, rowW)
	}
	img := cv.img
	dx := img.Bounds().Dx()
	// 当前画布 UI 的有效范围（nd 已 clamp 成整数坐标）
	ux0, ux1, uy0, uy1 := 0, 0, 0, 0
	if !nd.empty() {
		ux0, ux1 = int(nd.x0), int(nd.x1)
		uy0, uy1 = int(nd.y0), int(nd.y1)
		if ux0 < x0 {
			ux0 = x0
		}
		if ux1 > x1 {
			ux1 = x1
		}
		if uy0 < y0 {
			uy0 = y0
		}
		if uy1 > y1 {
			uy1 = y1
		}
	}
	for y := y0; y < y1; y++ {
		tmp := mapRowBuf[:rowW]
		// 1) 地图成品帧拷贝（左缘前的列写透明 0）
		cs := x0
		if cs < mx0 {
			n := mx0 - x0
			if n > 0 {
				for i := 0; i < n*2; i++ {
					tmp[i] = 0
				}
			}
			cs = mx0
		}
		so := (y-my0)*rw*2 + (cs-mx0)*2
		copy(tmp[(cs-x0)*2:], d.mapPix[so:so+(x1-cs)*2])
		// 1b) 左缘羽化带按当前 fb0 实时混色
		d.featherRow(tmp, y, x0, x1)
		// 2) 叠当前帧 UI（只在 nd 范围内扫）
		if ux0 < ux1 && y >= uy0 && y < uy1 {
			base := y * dx
			for x := ux0; x < ux1; x++ {
				o := (base + x) * 4
				a := img.Pix[o+3]
				if a == 0 {
					continue
				}
				r, g, bl := img.Pix[o], img.Pix[o+1], img.Pix[o+2]
				if a < 0xff {
					r = byte(int(r) * 255 / int(a))
					g = byte(int(g) * 255 / int(a))
					bl = byte(int(bl) * 255 / int(a))
					p := (x - x0) * 2
					mv := uint16(tmp[p]) | uint16(tmp[p+1])<<8
					r = mix8(exp5[(mv>>11)&0x1F], r, a)
					g = mix8(exp6[(mv>>5)&0x3F], g, a)
					bl = mix8(exp5[mv&0x1F], bl, a)
				}
				v := pack565(r, g, bl)
				p := (x - x0) * 2
				tmp[p] = byte(v)
				tmp[p+1] = byte(v >> 8)
			}
		}
		do := y*d.lineLen + x0*2
		copy(d.mem[do:do+rowW], tmp)
	}
}

// featherRow 单纯透明羽化：在羽化带内按 k（smoothstep，左 0 → 右 255）用
// 4×4 Bayer 有序抖动决定每个像素写透明色键 0 还是地图色：
//
//	k 越小透明像素越多（完全透出底下 fb0 原厂画面），k=255 全为地图像素。
//
// 不需要读 fb0 混色；地图像素若算出来是 0 要改成 1，避免被色键当透明。
func (d *fbDev) featherRow(tmp []byte, y, x0, x1 int) {
	// 圆角模式：整张地图做成内缩的圆角卡片（四边露出原厂底图 + 1px 描边），
	// 由 cardRow 处理整行；非圆角模式走下面原 112px Bayer 抖动渐隐。
	if mapCornerMask.Load() {
		d.cardRow(tmp, y, x0, x1)
		return
	}
	bx0 := x0
	if bx0 < mapDstX0 {
		bx0 = mapDstX0
	}
	bx1 := x1
	if bx1 > mapDstX0+mapFeatherW {
		bx1 = mapDstX0 + mapFeatherW
	}
	if bx0 >= bx1 {
		return
	}
	for x := bx0; x < bx1; x++ {
		k := int(mapFeatherK[x-mapDstX0])
		if k >= 255 {
			continue
		}
		p := (x - x0) * 2
		if int(mapBayer4[(y&3)<<2|(x&3)])*16+8 < k {
			v := uint16(tmp[p]) | uint16(tmp[p+1])<<8
			if v == 0 {
				tmp[p] = 1
				tmp[p+1] = 0
			}
		} else {
			tmp[p] = 0
			tmp[p+1] = 0
		}
	}
}

// 圆角模式的地图卡片：地图整体内缩 mapCardInset px（四边露出原厂 fb0 底图），
// 圆角半径同仪表 R 角（cornerMaskR），卡片内缘 1px 立体描边（夜间亮灰高光、
// 白天深灰细线）。非圆角模式不内缩、不描边（保持铺满 + 抖动渐隐）。
const mapCardInset = 8

// cardRow 圆角模式的地图行处理（覆盖整行地图区 [max(x0,mapDstX0), x1)）：
//   - 卡片外（内缩后外框之外、圆角之外）写透明色键 0 → 透出原厂 fb0；
//   - 卡片内缘 1px 与圆角弧 1px 描边（4×4 超采样抗锯齿）；
//   - 其余保持地图像素不动。
func (d *fbDev) cardRow(tmp []byte, y, x0, x1 int) {
	ix0 := mapDstX0 + mapCardInset
	iy0 := mapCardInset
	ix1 := mapDstX1 - mapCardInset
	iy1 := frameH - mapCardInset
	// 描边色在此处算（不能放包级 var：pack565 依赖 init() 里才填好的 code5/code6 表，
	// 包级变量初始化早于 init，会得到 0=色键透明）。
	stroke := pack565(112, 120, 132)
	if mapUiNight.Load() {
		stroke = pack565(188, 198, 212)
	}
	c0 := x0
	if c0 < mapDstX0 {
		c0 = mapDstX0
	}
	if c0 >= x1 {
		return
	}
	if y < iy0 || y >= iy1 {
		for x := c0; x < x1; x++ {
			p := (x - x0) * 2
			tmp[p] = 0
			tmp[p+1] = 0
		}
		return
	}
	const R = cornerMaskR
	for x := c0; x < x1; x++ {
		p := (x - x0) * 2
		if x < ix0 || x >= ix1 {
			tmp[p] = 0
			tmp[p+1] = 0
			continue
		}
		// 四个圆角块：R×R 内用 4×4 子采样按到角圆心距离判定内/外/描边
		inCorner := false
		ccx, ccy := 0.0, 0.0
		switch {
		case x < ix0+R && y < iy0+R:
			ccx, ccy, inCorner = float64(ix0+R), float64(iy0+R), true
		case x >= ix1-R && y < iy0+R:
			ccx, ccy, inCorner = float64(ix1-R), float64(iy0+R), true
		case x < ix0+R && y >= iy1-R:
			ccx, ccy, inCorner = float64(ix0+R), float64(iy1-R), true
		case x >= ix1-R && y >= iy1-R:
			ccx, ccy, inCorner = float64(ix1-R), float64(iy1-R), true
		}
		if inCorner {
			rf := float64(R)
			r1 := rf - 1.0
			covIn, covStroke := 0, 0
			for sy := 0; sy < 4; sy++ {
				py := float64(y) + (float64(sy)+0.5)*0.25 - ccy
				for sx := 0; sx < 4; sx++ {
					px := float64(x) + (float64(sx)+0.5)*0.25 - ccx
					dd := px*px + py*py
					if dd <= rf*rf {
						covIn++
						if dd > r1*r1 {
							covStroke++
						}
					}
				}
			}
			if covIn == 0 {
				tmp[p] = 0
				tmp[p+1] = 0
				continue
			}
			bay := int(mapBayer4[(y&3)<<2|(x&3)])
			if covStroke > 0 && (covStroke >= 8 || bay < covStroke) {
				tmp[p] = byte(stroke)
				tmp[p+1] = byte(stroke >> 8)
				continue
			}
			if covIn < 16 && bay < 16-covIn {
				tmp[p] = 0
				tmp[p+1] = 0
			}
			continue
		}
		// 直边 1px 描边（角块已在上分支处理）
		if y == iy0 || y == iy1-1 || x == ix0 || x == ix1-1 {
			tmp[p] = byte(stroke)
			tmp[p+1] = byte(stroke >> 8)
		}
	}
}

// mapBayer4 4×4 Bayer 有序抖动矩阵（阈值 0..15）。
var mapBayer4 = [16]uint8{0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5}
