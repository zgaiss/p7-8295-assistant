//go:build linux

package main

// 地图重绘开启时的上屏快路径（语义与 fb.blit 一致）。
//
// 2.25.27 起地图帧由后台「成品帧工厂」预合成：地图底 + 左缘羽化都已在
// ecMapLoop 里做完（mapFrame.pix 是可直接上屏的成品 565，见 featherMapPix），
// 这里不再逐像素算羽化，只做：
//   1) 按行把地图成品帧拷进行缓冲（纯 memcpy 级）；
//   2) 只对画布 a>0 的 UI 像素做覆盖写入（半透明像素与行内地图底混色）；
//   3) 每行拼好后一次性 copy 进 fb1——不会出现「底已写、UI 未盖」的中间态
//      （2027-01-01 实车踩过：分两遍直接写 fb1 会造成细微横线样闪）。
//
// 左缘羽化（v2.25.17 引入）：输出 = 地图色×k + fb0 同坐标色×(1-k)，
// k 是 smoothstep 0→255，等同于「左缘渐变透明、透出底下原厂画面」。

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
