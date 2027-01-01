//go:build linux

package main

// 硬件地图帧消费循环：从 p7maphw 共享槽读 688-stride 565 成品帧 → 拷成紧凑 685 宽 →
// 做左缘羽化（读 fb0 背景）→ 发布到成品帧队列，后续上屏链路与软件解码完全一致。
// 返回 false 表示硬解链路不可用/失败，调用方回落软件解码。

import (
	"time"
)

func ecMapLoopHW() bool {
	wait := time.Now()
	for !hwmapReady() {
		if hwmapStatus() == 2 {
			return false
		}
		if time.Since(wait) > 3*time.Second {
			return false
		}
		hwmapBeat()
		time.Sleep(30 * time.Millisecond)
	}
	lg := dbgLog()
	lg.Printf("ecmap: 硬解链路就绪（VPU JPEG 硬解 + G2D 缩放/转 565）")

	var bg mapBgReader
	var lastSeq uint32
	var seq uint64
	var lastProdBeat uint32
	prodSeen := time.Now()

	for {
		hwmapBeat()
		if !ecMapActive.Load() {
			hwmapSetActive(false)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		hwmapSetActive(true)

		// 生产者心跳检查：助手异常退出后回落软件解码
		if pb := hwmapProdBeat(); pb != lastProdBeat {
			lastProdBeat = pb
			prodSeen = time.Now()
		} else if time.Since(prodSeen) > 5*time.Second {
			lg.Printf("ecmap: 硬解助手心跳超时，回落软件解码")
			hwmapStop()
			return false
		}

		if raw, hseq, ok := hwmapPoll(); ok && hseq != lastSeq {
			lastSeq = hseq
			pix := make([]byte, mapDstW*mapDstH*2)
			rowSrc := hwSlotStride * 2
			rowDst := mapDstW * 2
			for y := 0; y < mapDstH; y++ {
				copy(pix[y*rowDst:(y+1)*rowDst], raw[y*rowSrc:y*rowSrc+rowDst])
			}
			if bg == nil {
				bg = openMapBg()
			}
			if bg != nil {
				featherMapPix(pix, bg)
			}
			seq++
			fr := &mapFrame{seq: seq, pix: pix}
			ecMapCur.Store(fr)
			ecMapPush(fr)
		}
		if hwmapStatus() == 2 {
			lg.Printf("ecmap: 硬解链路失败(code=%d)，回落软件解码", hwmapErrCode())
			hwmapStop()
			return false
		}
		time.Sleep(40 * time.Millisecond)
	}
}
