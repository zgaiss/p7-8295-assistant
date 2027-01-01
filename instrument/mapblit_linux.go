//go:build linux

package main

// 地图重绘开启时的上屏快路径（语义与 fb.blit 完全一致）。
//
// 为什么单独一条路径：
//   通用 blit 每像素都要判 a / inMap 再决定写什么，1.37M 像素在仪表 CPU 上要
//   ~100ms；开了地图后透明像素还得逐个去读地图底，实测上屏翻倍（106→190ms+）。
//   这里换个顺序：
//     1) 先按行把「底」整体铺好——地图行 copy 565 / 非地图行写 0（memcpy 级）；
//     2) 再扫一遍画布，只对 a>0 的 UI 像素做覆盖写入。
//   绝大部分透明像素就等于整块 memcpy，不再逐像素分支。
//
// 左缘透明羽化：mapFeatherW 列内输出 = 地图色×k + fb0 同坐标色×(1-k)，
// k 是 smoothstep 0→255。等于「左缘渐变透明、透出底下的原厂画面」——
// 仿原厂地图卡左缘暗角但略宽；不再用纯色渐隐（纯色会在亮地图边缘留脏边）。

var mapZeroBuf []byte

// mapRowBuf 行合成缓冲：每行先在内存里把「底 + UI」拼完，再一次性 copy 进 fb1。
// 原来分两遍直接写 fb1（先整行铺底、再逐像素盖 UI）：屏幕扫描线若正好扫在两遍
// 之间，这一行会短暂显示「只有地图底、UI 还没盖」→ 肉眼是细微的横线样闪烁
// （2027-01-01 实车反馈：只在地图重绘开启时出现、昼夜都有；2.25.17 换成
// blitWithMap 两遍写之后引入，2.25.14~16 的通用 blit 是单遍写没这问题）。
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
	var bg *bgDev
	if d.bg != nil && d.bg.mem != nil && d.bg.w >= d.w && d.bg.h >= d.h {
		bg = d.bg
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
			// 中段 [cs, ce) 地图
			cs := x0
			if cs < mx0 {
				cs = mx0
			}
			ce := x1
			if ce > mx1 {
				ce = mx1
			}
			if cs < ce {
				// 羽化列 [cs, fEnd)
				fEnd := mx0 + mapFeatherW
				if fEnd > ce {
					fEnd = ce
				}
				for x := cs; x < fEnd; x++ {
					mo := (x - mx0) * 2
					v := uint16(mrow[mo]) | uint16(mrow[mo+1])<<8
					k := int(mapFeatherK[x-mx0])
					if bg != nil && k < 255 {
						mr := int(exp5[(v>>11)&0x1F])
						mg := int(exp6[(v>>5)&0x3F])
						mb := int(exp5[v&0x1F])
						fr, fg, fb := bg.rgbAt(x, y)
						r := uint8((mr*k + int(fr)*(255-k) + 127) / 255)
						g := uint8((mg*k + int(fg)*(255-k) + 127) / 255)
						bl := uint8((mb*k + int(fb)*(255-k) + 127) / 255)
						v = pack565(r, g, bl)
						if v == 0 {
							v = 1
						}
					}
					tmp[(x-x0)*2] = byte(v)
					tmp[(x-x0)*2+1] = byte(v >> 8)
				}
				// 余下地图列直接拷贝
				ps := cs
				if ps < fEnd {
					ps = fEnd
				}
				if ps < ce {
					copy(tmp[(ps-x0)*2:(ce-x0)*2], mrow[(ps-mx0)*2:(ce-mx0)*2])
				}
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
						mo := (x - mx0) * 2
						mv := uint16(mrow[mo]) | uint16(mrow[mo+1])<<8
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
