//go:build linux

package main

// bgFastScan 用 fb0 的 mmap 内存直读扫描 zone 内的 UI 像素并写进画布（px 为 RGBA 预乘）。
// dark=false 取亮像素（lum>=thr，夜间）；dark=true 取暗像素（lum<=thr，白天）。
// 返回值：写入像素的包围盒、是否写过、是否走了快路径（false 时调用方回落 cv.bg.at）。
func bgFastScan(bg bgPix, z mapUiZone, W int, px []byte, thr int, dark bool) (minx, miny, maxx, maxy int, wrote, fast bool) {
	d, ok := bg.(*bgDev)
	if !ok || d == nil || d.mem == nil || d.w < frameW || d.h < frameH {
		return 0, 0, 0, 0, false, false
	}
	minx, miny, maxx, maxy = z.x1, z.y1, z.x0, z.y0
	for y := z.y0; y < z.y1 && y < frameH; y++ {
		base := y * W
		rowOff := y * d.lineLen
		for x := z.x0; x < z.x1 && x < frameW; x++ {
			p := rowOff + x*4
			if p+4 > len(d.mem) {
				continue
			}
			v := uint32(d.mem[p]) | uint32(d.mem[p+1])<<8 | uint32(d.mem[p+2])<<16 | uint32(d.mem[p+3])<<24
			r, g, b := uint8(v>>d.rOff), uint8(v>>d.gOff), uint8(v>>d.bOff)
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
