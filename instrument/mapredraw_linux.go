//go:build linux

package main

// bgFastScan 用 fb0 的 mmap 内存直读扫描 zone 内亮像素并写进画布（px 为 RGBA 预乘）。
// 返回值：写入像素的包围盒、是否写过、是否走了快路径（false 时调用方回落 cv.bg.at）。
func bgFastScan(bg bgPix, z mapUiZone, W int, px []byte) (minx, miny, maxx, maxy int, wrote, fast bool) {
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
			if (int(r)*299+int(g)*587+int(b)*114)/1000 < z.lum {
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

// mapFeatherProbe 从 fb0 采样地图左缘外侧的背景色（三个点取中位亮度）作为羽化底色：
// 夜间原厂背景近黑、白天近浅，羽化颜色自动跟着昼夜走。
func mapFeatherProbe(bg bgPix) {
	if bg == nil {
		return
	}
	d, ok := bg.(*bgDev)
	if !ok || d == nil || d.mem == nil {
		return
	}
	xs := mapDstX0 - 10
	var cols [3][3]uint8
	var lums [3]int
	ys := [3]int{240, 360, 480}
	for i, y := range ys {
		r, g, b, ok2 := d.at(xs, y)
		if !ok2 {
			return
		}
		cols[i] = [3]uint8{r, g, b}
		lums[i] = int(r)*299 + int(g)*587 + int(b)*114
	}
	// 中位亮度那个点
	mi := 1
	if (lums[0] <= lums[1] && lums[0] >= lums[2]) || (lums[0] >= lums[1] && lums[0] <= lums[2]) {
		mi = 0
	} else if (lums[2] <= lums[1] && lums[2] >= lums[0]) || (lums[2] >= lums[1] && lums[2] <= lums[0]) {
		mi = 2
	}
	mapFeatherBase.Store(uint32(cols[mi][0])<<16 | uint32(cols[mi][1])<<8 | uint32(cols[mi][2]))
}
