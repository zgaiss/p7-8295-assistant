//go:build linux

package main

import (
	"log"
	"time"
	"unsafe"
)

// bgFastScan 用 fb0 的 mmap 内存直读扫描 zone 内的 UI 像素并写进画布（px 为 RGBA 预乘）。
// dark=false 取亮像素（lum>=thr，夜间）；dark=true 取暗像素（lum<=thr，白天）。
// 返回值：写入像素的包围盒、是否写过、是否走了快路径（false 时调用方回落 cv.bg.at）。
func bgFastScan(bg bgPix, z mapUiZone, W int, px []byte, thr int, dark bool) (minx, miny, maxx, maxy int, wrote, fast bool) {
	d, ok := bg.(*bgDev)
	if !ok || d == nil || d.mem == nil || d.w < frameW || d.h < frameH {
		return 0, 0, 0, 0, false, false
	}
	minx, miny, maxx, maxy = z.x1, z.y1, z.x0, z.y0
	x1 := z.x1
	if x1 > frameW {
		x1 = frameW
	}
	if z.x0 < 0 {
		z.x0 = 0
	}
	// fb0 显存是 uncached/write-combine 映射：逐字节读 4 次比一次 32-bit 读慢得多
	// （实车实测 paint 段被这 11 万像素的 fb0 逐字节读拖到 140ms+）。
	mem := d.mem
	lineLen := d.lineLen
	rOff, gOff, bOff := d.rOff, d.gOff, d.bOff
	for y := z.y0; y < z.y1 && y < frameH; y++ {
		base := y * W
		rowOff := y * lineLen
		if rowOff+x1*4 > len(mem) {
			continue
		}
		for x := z.x0; x < x1; x++ {
			p := rowOff + x*4
			v := *(*uint32)(unsafe.Pointer(&mem[p]))
			r, g, b := uint8(v>>rOff), uint8(v>>gOff), uint8(v>>bOff)
			lm := (int(r)*299 + int(g)*587 + int(b)*114) / 1000
			if dark {
				if lm > thr {
					continue
				}
			} else if lm < thr {
				continue
			}
			o := (base + x) * 4
			px[o] = r
			px[o+1] = g
			px[o+2] = b
			px[o+3] = 0xFF
			wrote = true
			if x < minx {
				minx = x
			}
			if x > maxx {
				maxx = x
			}
			if y < miny {
				miny = y
			}
			if y > maxy {
				maxy = y
			}
		}
	}
	return minx, miny, maxx, maxy, wrote, true
}

// openMapBg 给成品帧工厂开一份独立的 fb0 只读映射（与主循环 fb.bg 互不影响）；
// 拿不到 fb0 时返回 nil，羽化退化为不混色（保持地图原像素）。
func openMapBg() mapBgReader {
	d := openBG()
	if d == nil {
		return nil
	}
	return d
}

// scanMapUiZone 把单个直通区从 fb0 扫进 zone 局部 RGBA 缓冲，返回写入像素包围盒。
func scanMapUiZone(d *bgDev, z mapUiZone, thr int, dark bool, out []byte) (minx, miny, maxx, maxy int, wrote bool) {
	zw := z.x1 - z.x0
	zh := z.y1 - z.y0
	minx, miny, maxx, maxy = z.x1, z.y1, z.x0, z.y0
	if zw <= 0 || zh <= 0 || len(out) < zw*zh*4 {
		return 0, 0, 0, 0, false
	}
	clear(out[:zw*zh*4])
	x1 := z.x1
	if x1 > frameW {
		x1 = frameW
	}
	y1 := z.y1
	if y1 > frameH {
		y1 = frameH
	}
	mem := d.mem
	lineLen := d.lineLen
	rOff, gOff, bOff := d.rOff, d.gOff, d.bOff
	if z.bluePick {
		// 只抠蓝色车道指引块：逐行找蓝色像素范围，范围内整行输出（含块内白箭头）。
		wrote = false
		minx, miny, maxx, maxy = z.x1, z.y1, z.x0, z.y0
		for y := z.y0; y < y1; y++ {
			rowOff := y * lineLen
			if rowOff+x1*4 > len(mem) {
				continue
			}
			bl, br := -1, -1
			for x := z.x0; x < x1; x++ {
				v := *(*uint32)(unsafe.Pointer(&mem[rowOff+x*4]))
				r, g, b := int(uint8(v>>rOff)), int(uint8(v>>gOff)), int(uint8(v>>bOff))
				if b >= 90 && b-r >= 50 && b-g >= 30 {
					if bl < 0 {
						bl = x
					}
					br = x
				}
			}
			if bl < 0 {
				continue
			}
			lo, hi := bl-1, br+1
			if lo < z.x0 {
				lo = z.x0
			}
			if hi >= x1 {
				hi = x1 - 1
			}
			rowBase := (y - z.y0) * zw * 4
			for x := lo; x <= hi; x++ {
				v := *(*uint32)(unsafe.Pointer(&mem[rowOff+x*4]))
				o := rowBase + (x-z.x0)*4
				out[o] = uint8(v >> rOff)
				out[o+1] = uint8(v >> gOff)
				out[o+2] = uint8(v >> bOff)
				out[o+3] = 0xFF
			}
			wrote = true
			if lo < minx {
				minx = lo
			}
			if hi > maxx {
				maxx = hi
			}
			if y < miny {
				miny = y
			}
			if y > maxy {
				maxy = y
			}
		}
		return minx, miny, maxx, maxy, wrote
	}
	for y := z.y0; y < y1; y++ {
		rowOff := y * lineLen
		if rowOff+x1*4 > len(mem) {
			continue
		}
		rowBase := (y - z.y0) * zw * 4
		for x := z.x0; x < x1; x++ {
			p := rowOff + x*4
			v := *(*uint32)(unsafe.Pointer(&mem[p]))
			r, g, b := uint8(v>>rOff), uint8(v>>gOff), uint8(v>>bOff)
			lm := (int(r)*299 + int(g)*587 + int(b)*114) / 1000
			if dark {
				if lm > thr {
					continue
				}
			} else if lm < thr {
				continue
			}
			o := rowBase + (x-z.x0)*4
			out[o] = r
			out[o+1] = g
			out[o+2] = b
			out[o+3] = 0xFF
			wrote = true
			if x < minx {
				minx = x
			}
			if x > maxx {
				maxx = x
			}
			if y < miny {
				miny = y
			}
			if y > maxy {
				maxy = y
			}
		}
	}
	return minx, miny, maxx, maxy, wrote
}

// scanMapUiFromSlot 从 helper 用 G2D 拷到共享内存的 3 区 BGRA 缓冲里做阈值筛选，
// 输出 zone 局部 RGBA 缓存（与直接扫描语义一致，但读的是 cached 内存）。
func scanMapUiFromSlot(slot []byte, night bool, out []mapUiZoneCache) {
	zoffs := [4]int{0, 688 * 60 * 4, 688*60*4 + 600*60*4, 688*60*4 + 600*60*4 + 372*104*4}
	strides := [4]int{688, 600, 372, 192}
	for i, z := range mapUiZones {
		b := &out[i]
		zw := z.x1 - z.x0
		zh := z.y1 - z.y0
		if zw <= 0 || zh <= 0 || len(b.pix) < zw*zh*4 {
			continue
		}
		thr, dark := z.lum, false
		if !night {
			thr, dark = z.dayLum, true
		}
		clear(b.pix[:zw*zh*4])
		src := slot[zoffs[i]:]
		stride4 := strides[i] * 4
		if len(src) < (zh-1)*stride4+zw*4 {
			continue
		}
		if z.bluePick {
			minx, miny, maxx, maxy := z.x1, z.y1, z.x0, z.y0
			wrote := false
			for y := 0; y < zh; y++ {
				row := src[y*stride4:]
				bl, br := -1, -1
				for x := 0; x < zw; x++ {
					p := x * 4
					b0, g0, r0 := int(row[p]), int(row[p+1]), int(row[p+2])
					if b0 >= 90 && b0-r0 >= 50 && b0-g0 >= 30 {
						if bl < 0 {
							bl = x
						}
						br = x
					}
				}
				if bl < 0 {
					continue
				}
				lo, hi := bl-1, br+1
				if lo < 0 {
					lo = 0
				}
				if hi >= zw {
					hi = zw - 1
				}
				outBase := y * zw * 4
				for x := lo; x <= hi; x++ {
					p := x * 4
					o := outBase + p
					b.pix[o] = row[p+2]
					b.pix[o+1] = row[p+1]
					b.pix[o+2] = row[p]
					b.pix[o+3] = 0xFF
				}
				wrote = true
				if z.x0+lo < minx {
					minx = z.x0 + lo
				}
				if z.x0+hi > maxx {
					maxx = z.x0 + hi
				}
				if z.y0+y < miny {
					miny = z.y0 + y
				}
				if z.y0+y > maxy {
					maxy = z.y0 + y
				}
			}
			b.wrote = wrote
			b.minx, b.miny, b.maxx, b.maxy = minx, miny, maxx, maxy
			continue
		}
		minx, miny, maxx, maxy := z.x1, z.y1, z.x0, z.y0
		wrote := false
		for y := 0; y < zh; y++ {
			row := src[y*stride4:]
			outBase := y * zw * 4
			for x := 0; x < zw; x++ {
				p := x * 4
				b0, g0, r0 := row[p], row[p+1], row[p+2]
				lm := (int(r0)*299 + int(g0)*587 + int(b0)*114) / 1000
				if dark {
					if lm > thr {
						continue
					}
				} else if lm < thr {
					continue
				}
				o := outBase + p
				b.pix[o] = r0
				b.pix[o+1] = g0
				b.pix[o+2] = b0
				b.pix[o+3] = 0xFF
				wrote = true
				sx := z.x0 + x
				sy := z.y0 + y
				if sx < minx {
					minx = sx
				}
				if sx > maxx {
					maxx = sx
				}
				if sy < miny {
					miny = sy
				}
				if sy > maxy {
					maxy = sy
				}
			}
		}
		b.wrote = wrote
		b.minx, b.miny, b.maxx, b.maxy = minx, miny, maxx, maxy
	}
}

// mapUiScanLoop 后台定时读取 helper 用 G2D 拷好的 fb0 直通区（fallback：直接扫 fb0）。
// 结果双缓冲发布，主循环 paintMapUi 只做缓存 replay。
func mapUiScanLoop(lg *log.Logger) {
	var bufs [2][]mapUiZoneCache
	for i := 0; i < 2; i++ {
		bufs[i] = make([]mapUiZoneCache, len(mapUiZones))
		for j, z := range mapUiZones {
			zw := z.x1 - z.x0
			zh := z.y1 - z.y0
			if zw > 0 && zh > 0 {
				bufs[i][j].pix = make([]byte, zw*zh*4)
			}
		}
	}
	mapUiMu.Lock()
	mapUiBufs[0], mapUiBufs[1] = bufs[0], bufs[1]
	mapUiMu.Unlock()

	var bgd *bgDev
	var lastUiSeq uint32
	var lastNight bool
	nightSet := false
	lastDirect := time.Time{}
	cur := 0
	logged := false
	for {
		if !mapUiScanActive.Load() {
			time.Sleep(60 * time.Millisecond)
			continue
		}
		night := mapUiNight.Load()
		if slot, seq, ok := hwmapUIPoll(); ok {
			if seq != lastUiSeq || !nightSet || night != lastNight {
				next := 1 - cur
				scanMapUiFromSlot(slot, night, bufs[next])
				mapUiMu.Lock()
				mapUiPub = next
				mapUiCacheNight = night
				mapUiCacheReady = true
				mapUiMu.Unlock()
				cur = next
				lastUiSeq = seq
				lastNight = night
				nightSet = true
				if !logged {
					logged = true
					lg.Printf("paintMapUi: 后台直通区扫描已就绪（G2D 缓存，3 区）")
				}
			}
			time.Sleep(15 * time.Millisecond)
			continue
		}
		// fallback：helper 不可用/未就绪时直接扫 fb0（较慢，180ms 一次）
		if bgd == nil {
			if b := openMapBg(); b != nil {
				bgd, _ = b.(*bgDev)
			}
			if bgd == nil || bgd.mem == nil {
				time.Sleep(100 * time.Millisecond)
				continue
			}
		}
		if !lastDirect.IsZero() && night == lastNight && time.Since(lastDirect) < 180*time.Millisecond {
			time.Sleep(25 * time.Millisecond)
			continue
		}
		next := 1 - cur
		for j, z := range mapUiZones {
			thr, dark := z.lum, false
			if !night {
				thr, dark = z.dayLum, true
			}
			b := &bufs[next][j]
			b.minx, b.miny, b.maxx, b.maxy, b.wrote = scanMapUiZone(bgd, z, thr, dark, b.pix)
		}
		mapUiMu.Lock()
		mapUiPub = next
		mapUiCacheNight = night
		mapUiCacheReady = true
		mapUiMu.Unlock()
		cur = next
		lastNight = night
		nightSet = true
		lastDirect = time.Now()
	}
}

// startMapUiScanner 启动后台 fb0 直通 UI 扫描（daemon 主循环调用）。
func startMapUiScanner(lg *log.Logger) {
	go mapUiScanLoop(lg)
}
