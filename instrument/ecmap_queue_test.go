package main

import (
	"testing"
	"time"
)

type fakeMapBg struct{}

func (fakeMapBg) rgbAt(x, y int) (uint8, uint8, uint8) { return 0, 0, 0 }

// 队列：按延迟节拍吐出、满员丢最旧、immediate 立即取。
func TestECMapQueue(t *testing.T) {
	ecMapDropQueue()
	ecMapCur.Store(nil)
	defer func() {
		ecMapDropQueue()
		ecMapCur.Store(nil)
	}()

	mk := func(seq uint64) *mapFrame { return &mapFrame{seq: seq} }

	// 只有 1 帧、delay=1：非 immediate 不吐（等凑够/超时）；immediate 立即吐
	ecMapPush(mk(1))
	if fr := ecMapPop(false); fr != nil {
		t.Fatalf("delay=%d 时 1 帧不应立刻上屏，got seq=%d", mapQueueDelay, fr.seq)
	}
	if fr := ecMapPop(true); fr == nil || fr.seq != 1 {
		t.Fatalf("immediate 应取到 seq=1，got %v", fr)
	}
	// immediate 取最新并清空积压
	ecMapPush(mk(11))
	ecMapPush(mk(12))
	ecMapPush(mk(13))
	if fr := ecMapPop(true); fr == nil || fr.seq != 13 {
		t.Fatalf("immediate 应取最新 seq=13，got %v", fr)
	}
	ecMapQ.Lock()
	n0 := len(ecMapQ.items)
	ecMapQ.Unlock()
	if n0 != 0 {
		t.Fatalf("immediate 后应清空积压，剩 %d 帧", n0)
	}
	ecMapDropQueue()

	// 连压 5 帧，容量 3：只保留最后 3 帧（3,4,5），且按序吐出
	for i := uint64(2); i <= 6; i++ {
		ecMapPush(mk(i))
	}
	ecMapQ.Lock()
	n := len(ecMapQ.items)
	ecMapQ.Unlock()
	if n != mapQueueCap {
		t.Fatalf("队列长度 %d，应为 %d", n, mapQueueCap)
	}
	var got []uint64
	for {
		fr := ecMapPop(false)
		if fr == nil {
			break
		}
		got = append(got, fr.seq)
		if len(got) > mapQueueCap {
			break
		}
	}
	// 保留 1 帧缓冲（mapQueueDelay=1）：3 帧里先吐 4、5，最后一帧 6 留队
	if len(got) != mapQueueCap-mapQueueDelay || got[0] != 4 || got[len(got)-1] != 5 {
		t.Fatalf("应吐出 4,5 并留 1 帧缓冲，got %v", got)
	}
	if fr := ecMapPop(false); fr != nil {
		t.Fatalf("缓冲里只剩 1 帧，不应再吐，got seq=%d", fr.seq)
	}
	ecMapDropQueue()
	ecMapPush(mk(6))
	if fr := ecMapPop(true); fr == nil || fr.seq != 6 {
		t.Fatalf("把 6 加回去后 immediate 应取到 6，got %v", fr)
	}
}

// 队列超时兜底：生产者停更时，队首超过 mapHeadMaxWait 也要能吐出来。
func TestECMapQueueHeadTimeout(t *testing.T) {
	ecMapDropQueue()
	defer ecMapDropQueue()
	ecMapQ.Lock()
	ecMapQ.items = append(ecMapQ.items, mapQEntry{fr: &mapFrame{seq: 9}, at: time.Now().Add(-mapHeadMaxWait - time.Second)})
	ecMapQ.Unlock()
	if fr := ecMapPop(false); fr == nil || fr.seq != 9 {
		t.Fatalf("队首超时应可吐出，got %v", fr)
	}
}

// 羽化：左缘第 0 列 k=0 → 完全 fb0 背景；mapFeatherW 列起保持地图原像素。
func TestFeatherMapPix(t *testing.T) {
	pix := make([]byte, mapDstW*mapDstH*2)
	for i := 0; i+1 < len(pix); i += 2 {
		pix[i] = 0x00
		pix[i+1] = 0xF8 // 红
	}
	featherMapPix(pix, fakeMapBg{})
	v0 := uint16(pix[0]) | uint16(pix[1])<<8
	if v0 != 1 { // 纯黑会碰色键 0，代码兜底成 1
		t.Fatalf("左上角羽化应成全背景(0→1)，got %d", v0)
	}
	o := mapFeatherW * 2
	v1 := uint16(pix[o]) | uint16(pix[o+1])<<8
	if v1 != 0xF800 {
		t.Fatalf("羽化区外应保持地图原像素 0xF800，got %#x", v1)
	}
}
