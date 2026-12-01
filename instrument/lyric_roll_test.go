package main

import (
	"testing"
	"time"
)

func TestLyricRollForward(t *testing.T) {
	resetLyricRoll()
	now := time.Unix(1700000000, 0)
	at, anim := updateLyricRoll("A", "B", "song", now)
	if anim || at != 1 || lyrRoll.cur != "A" || lyrRoll.next != "B" {
		t.Fatalf("首帧应静止: at=%v anim=%v %+v", at, anim, lyrRoll)
	}
	at, anim = updateLyricRoll("B", "C", "song", now.Add(time.Second))
	if !anim || at != 0 {
		t.Fatalf("前进一行应开始动画: at=%v anim=%v", at, anim)
	}
	if lyrRoll.from != [3]string{"", "A", "B"} || lyrRoll.to != [3]string{"A", "B", "C"} {
		t.Fatalf("动画行窗口错: from=%v to=%v", lyrRoll.from, lyrRoll.to)
	}
	// 一半进度
	at, anim = updateLyricRoll("B", "C", "song", now.Add(time.Second+110*time.Millisecond))
	if !anim || at < 0.4 || at > 0.6 {
		t.Fatalf("动画中点: at=%v anim=%v", at, anim)
	}
	// 过 220ms 后落定
	at, anim = updateLyricRoll("B", "C", "song", now.Add(time.Second+300*time.Millisecond))
	if anim || at != 1 || lyrRoll.prev != "A" || lyrRoll.cur != "B" || lyrRoll.next != "C" {
		t.Fatalf("动画应结束: at=%v anim=%v %+v", at, anim, lyrRoll)
	}
}

func TestLyricRollJumpNoAnim(t *testing.T) {
	resetLyricRoll()
	now := time.Unix(1700000000, 0)
	updateLyricRoll("A", "B", "song", now)
	at, anim := updateLyricRoll("Z", "Y", "song", now.Add(time.Second))
	if anim || at != 1 || lyrRoll.prev != "A" || lyrRoll.cur != "Z" || lyrRoll.next != "Y" {
		t.Fatalf("跳行应直接切换: at=%v anim=%v %+v", at, anim, lyrRoll)
	}
}

func TestLyricRollSongChange(t *testing.T) {
	resetLyricRoll()
	now := time.Unix(1700000000, 0)
	updateLyricRoll("A", "B", "song1", now)
	if _, anim := updateLyricRoll("X", "Y", "song2", now.Add(time.Second)); anim {
		t.Fatal("换歌不应播放跨歌动画")
	}
	if lyrRoll.cur != "X" || lyrRoll.prev != "" {
		t.Fatalf("换歌应重置: %+v", lyrRoll)
	}
}

func TestLyricRows(t *testing.T) {
	resetLyricRoll()
	now := time.Unix(1700000000, 0)
	updateLyricRoll("A", "B", "song", now)
	updateLyricRoll("B", "C", "song", now.Add(time.Second))
	rows := lyricRows(0.5, true)
	if len(rows) != 4 {
		t.Fatalf("动画应画 4 行: %+v", rows)
	}
	if rows[0].text != "" || rows[1].text != "A" || rows[2].text != "B" || rows[3].text != "C" {
		t.Fatalf("行内容错: %+v", rows)
	}
	if rows[1].yAt != 0.5 || rows[2].yAt != 1.5 || rows[3].yAt != 2.5 {
		t.Fatalf("行位移错: %+v", rows)
	}
}

func TestLyricMarqueeOffset(t *testing.T) {
	now := time.Unix(1700000000, 0)
	if off := lyricMarqueeOffset(500, 600, now, now.Add(time.Second)); off != 0 {
		t.Fatalf("未超宽不应滚动: %v", off)
	}
	if off := lyricMarqueeOffset(1000, 600, now, now.Add(500*time.Millisecond)); off != 0 {
		t.Fatalf("起始停顿内不应滚动: %v", off)
	}
	// 停顿 600ms 后，1s 时滚了 400ms * 40px/s = 16px
	if off := lyricMarqueeOffset(1000, 600, now, now.Add(time.Second)); off < 15 || off > 17 {
		t.Fatalf("跑马灯偏移错: %v", off)
	}
	// 足够久后循环，不应无限增大
	if off := lyricMarqueeOffset(1000, 600, now, now.Add(time.Hour)); off > 1000 {
		t.Fatalf("跑马灯应循环: %v", off)
	}
}

func TestLyricScrollConfigDefault(t *testing.T) {
	c := defaultConfig()
	if !c.Features.lyricScroll() {
		t.Fatal("歌词滚动默认应开启")
	}
	off := false
	c.Features.LyricScroll = &off
	if c.Features.lyricScroll() {
		t.Fatal("显式 false 应关闭")
	}
}

func TestLyricRollSameLineNextRefresh(t *testing.T) {
	resetLyricRoll()
	now := time.Unix(1700000000, 0)
	updateLyricRoll("A", "A", "song", now)
	updateLyricRoll("A", "B", "song", now.Add(time.Second))
	if lyrRoll.cur != "A" || lyrRoll.next != "B" {
		t.Fatalf("同句重复时 next 应刷新: %+v", lyrRoll)
	}
	rows := lyricRows(1, false)
	if rows[2].text != "B" {
		t.Fatalf("静态下一行应为 B: %+v", rows)
	}
	if _, anim := updateLyricRoll("B", "C", "song", now.Add(2*time.Second)); !anim {
		t.Fatal("刷新后 B 应能按前进一行触发动画")
	}
}
