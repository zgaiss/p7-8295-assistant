//go:build linux

package main

import "unsafe"

// mapOEMWatch 采样式监测原厂 fb0 上「地图内容区」是否发生变化。
//
// 为什么需要：地图重绘的画面源 ECluster JPEG 可能停更——比如退出导航后原厂画面
// 已经变了，但 ECluster 还在重复写旧帧。此时我们若继续盖着旧地图，屏幕就与
// 「原厂当前画面」脱节。这里每帧对 fb0 地图内容区做便宜的抽样比较：原厂变了
// 而 ECluster 一段时间没有新帧时，就退出重绘、把画面让回原厂。
//
// 采样区域：x∈[mapDstX0, mapDstX0+mapFeatherW)（避开右侧直通 UI 区与底条，
// 上方避开顶条 y<60），y∈[72, 652)，每 8 行采一行：约 8 千像素 ≈ 32KB/帧。
type mapOEMWatch struct {
	last []uint32
	init bool
}

const (
	oemWatchY0   = 72
	oemWatchY1   = 652
	oemWatchStep = 8
)

// changed 报告原厂 fb0 地图内容区自上次调用以来是否变了（首次调用只建快照）。
func (w *mapOEMWatch) changed(bg bgPix) bool {
	b, ok := bg.(*bgDev)
	if !ok || b == nil || b.mem == nil || b.lineLen <= 0 {
		return false
	}
	x0, x1 := mapDstX0, mapDstX0+mapFeatherW
	rows := (oemWatchY1 - oemWatchY0 + oemWatchStep - 1) / oemWatchStep
	n := rows * (x1 - x0)
	if len(w.last) != n {
		w.last = make([]uint32, n)
		w.init = false
	}
	if !w.init {
		idx := 0
		for y := oemWatchY0; y < oemWatchY1; y += oemWatchStep {
			rowOff := y * b.lineLen
			if rowOff+x1*4 > len(b.mem) {
				idx += x1 - x0
				continue
			}
			for x := x0; x < x1; x++ {
				w.last[idx] = *(*uint32)(unsafe.Pointer(&b.mem[rowOff+x*4]))
				idx++
			}
		}
		w.init = true
		return false
	}
	diff := 0
	idx := 0
	mem := b.mem
	lineLen := b.lineLen
	for y := oemWatchY0; y < oemWatchY1; y += oemWatchStep {
		rowOff := y * lineLen
		if rowOff+x1*4 > len(mem) {
			idx += x1 - x0
			continue
		}
		for x := x0; x < x1; x++ {
			v := *(*uint32)(unsafe.Pointer(&mem[rowOff+x*4]))
			if v != w.last[idx] {
				w.last[idx] = v
				diff++
			}
			idx++
		}
	}
	// 阈值 24 像素（总采样约 8 千）：忽略零星抖动；地图画面变化会成片变化。
	return diff >= 24
}
