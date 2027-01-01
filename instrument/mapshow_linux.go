//go:build linux

package main

import (
	"bytes"
	"math/bits"
)

// 地图重绘的分区上屏状态（2.25.27「成品帧工厂 + 上屏纯贴图」）。
//
// 画布按列拆成两个互不重叠的域：
//   - 左域 [0, mapSplitX)：普通 blit（透明写 0 透出 fb0）
//   - 地图域 [mapSplitX, frameW)：开地图时走 blitWithMap（成品帧已预羽化），
//     新地图帧时走 blitMapReady（整块纯贴图 + nd 内叠 UI）
//
// 每个域单独做行级差异：左侧速度/功率等数字动一下只重刷那一行的左半屏，
// 不会再像以前那样把整行 1920px 都扫一遍（右侧地图区没变化就不碰）。
// last 是上一屏画布快照；reset 后靠与全零画布比较自然触发一次全量刷。

type mapShow struct {
	last []byte // frameW*frameH*4
}

func (m *mapShow) reset() {
	if m.last != nil {
		clear(m.last)
	}
}

func (m *mapShow) ensure() {
	if m.last == nil {
		m.last = make([]byte, frameW*frameH*4)
	}
}

// syncRange 把画布列域 [x0,x1) 的当前像素全部写入 last。
func (m *mapShow) syncRange(cv *canvas, x0, x1 int) {
	m.ensure()
	m.syncRows(cv, 0, frameH, x0, x1)
}

// syncRows 把第 [y0,y1) 行、列域 [x0,x1) 的当前画布像素写入 last。
func (m *mapShow) syncRows(cv *canvas, y0, y1, x0, x1 int) {
	rowB := frameW * 4
	img := cv.img.Pix
	s0, s1 := x0*4, x1*4
	for y := y0; y < y1; y++ {
		b := y * rowB
		copy(m.last[b+s0:b+s1], img[b+s0:b+s1])
	}
}

// blitFresh 新地图成品帧上屏：地图区整块按行合成写入 fb1（含 nd 内 UI），
// 然后把地图列同步进快照；左半屏交给 blitDiff 按差异补。
func (m *mapShow) blitFresh(fb *fbDev, cv *canvas, nd rect) {
	fb.blitMapReady(cv, nd)
	m.syncRange(cv, mapSplitX, frameW)
}

// blitDiff 对 box 的 y 范围内做分区行级差异上屏。
// forceMap=true 时地图域所有行强制重刷（用于关闭地图/回退原厂时把旧地图清干净）。
func (m *mapShow) blitDiff(fb *fbDev, cv *canvas, box rect, forceMap bool) {
	m.ensure()
	rowB := frameW * 4
	yA, yB := int(box.y0), int(box.y1)
	if yA < 0 {
		yA = 0
	}
	if yB > frameH {
		yB = frameH
	}
	if yA >= yB {
		return
	}
	leftStart, mapStart := -1, -1
	flushLeft := func(a, b int) {
		fb.blit(cv, rect{0, float64(a), float64(mapSplitX), float64(b)})
		m.syncRows(cv, a, b, 0, mapSplitX)
	}
	flushMap := func(a, b int) {
		fb.blit(cv, rect{float64(mapSplitX), float64(a), float64(frameW), float64(b)})
		m.syncRows(cv, a, b, mapSplitX, frameW)
	}
	for y := yA; y < yB; y++ {
		p0 := y * rowB
		lchg := false
		mchg := forceMap
		t0 := cv.tiles[y][0]
		t1 := cv.tiles[y][1]
		if !(lchg && mchg) && (t0 != 0 || t1 != 0) {
			cmpPix := func(x0, x1 int) bool {
				if x0 >= x1 {
					return false
				}
				a := p0 + x0*4
				b := p0 + x1*4
				return !bytes.Equal(cv.img.Pix[a:b], m.last[a:b])
			}
			checkRun := func(px0, px1 int) {
				if lchg && mchg {
					return
				}
				if px1 > frameW {
					px1 = frameW
				}
				if px0 < 0 {
					px0 = 0
				}
				if px0 < mapSplitX {
					le := px1
					if le > mapSplitX {
						le = mapSplitX
					}
					if !lchg && cmpPix(px0, le) {
						lchg = true
					}
				}
				if px1 > mapSplitX {
					ms := px0
					if ms < mapSplitX {
						ms = mapSplitX
					}
					if !mchg && cmpPix(ms, px1) {
						mchg = true
					}
				}
			}
			scanWord := func(word uint64, baseTile int) {
				w := word
				col := 0
				for w != 0 {
					tz := bits.TrailingZeros64(w)
					col += tz
					w >>= uint(tz)
					ones := bits.TrailingZeros64(^w)
					if ones == 0 {
						ones = 64
					}
					if ones > 64-col {
						ones = 64 - col
					}
					checkRun((baseTile+col)*16, (baseTile+col+ones)*16)
					if ones >= 64 {
						break
					}
					w >>= uint(ones)
					col += ones
				}
			}
			scanWord(t0, 0)
			scanWord(t1, 64)
		}
		if lchg {
			if leftStart < 0 {
				leftStart = y
			}
		} else if leftStart >= 0 {
			flushLeft(leftStart, y)
			leftStart = -1
		}
		if mchg {
			if mapStart < 0 {
				mapStart = y
			}
		} else if mapStart >= 0 {
			flushMap(mapStart, y)
			mapStart = -1
		}
	}
	if leftStart >= 0 {
		flushLeft(leftStart, yB)
	}
	if mapStart >= 0 {
		flushMap(mapStart, yB)
	}
}
