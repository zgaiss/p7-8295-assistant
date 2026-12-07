package main

// 原厂浮层遮挡检测：胎压过低时 OEM 会在左侧画一块 3D 车 + 左右两个 bar 读数，
// 盖住我们左位卡片的上一行。这块面板不走 D-Bus 事件（现有 popup 事件源里没有它），
// 所以直接采样 fb0（原厂层）：车身是一大片中性灰，背景是暗色渐变/地图线。
//
// 采样区取车身最稳的一段（x280–420、y220–440，逐 2px）。实测：
// 面板在屏时灰色占比 0.88–0.94，不在屏 ≤0.02（驻车夜景）。阈值 + 3 帧滞回防边界闪。
// 读的是 fb0，不读合成帧，所以不会被我们自己画的歌词干扰。

const (
	occlX0, occlX1 = 280, 420
	occlY0, occlY1 = 220, 440

	occlGrayOn  = 0.45 // 超过它算「面板在屏」
	occlGrayOff = 0.30 // 低于它算「面板不在」
	occlNeed    = 3    // 连续命中帧数
)

var (
	occlHits   int
	occlActive bool // 当前判定：左侧被原厂胎压面板占用
)

// occlGray 统计采样区里「车身灰」像素占比：
// 亮度 40–200、RGB 极差 ≤50（排除纯黑背景、浅色底图、以及彩色文字）。
func occlGray(bg bgPix) (float64, bool) {
	if bg == nil {
		return 0, false
	}
	n, gray := 0, 0
	for y := occlY0; y < occlY1; y += 2 {
		for x := occlX0; x < occlX1; x += 2 {
			r, g, b, ok := bg.at(x, y)
			if !ok {
				continue
			}
			n++
			l := 0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(b)
			mx, mn := r, r
			if g > mx {
				mx = g
			}
			if g < mn {
				mn = g
			}
			if b > mx {
				mx = b
			}
			if b < mn {
				mn = b
			}
			if l >= 40 && l <= 200 && int(mx)-int(mn) <= 50 {
				gray++
			}
		}
	}
	if n == 0 {
		return 0, false
	}
	return float64(gray) / float64(n), true
}

// detectOEMLeft 每帧调一次：返回左侧是否被原厂胎压面板占用（带滞回）。
func detectOEMLeft(bg bgPix) bool {
	f, ok := occlGray(bg)
	if !ok {
		occlHits, occlActive = 0, false
		return false
	}
	switch {
	case f >= occlGrayOn:
		occlHits++
	case f <= occlGrayOff:
		occlHits = 0
	}
	if occlHits >= occlNeed {
		occlActive = true
	}
	if occlHits == 0 {
		occlActive = false
	}
	return occlActive
}
