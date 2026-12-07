package main

// 歌词滚动：左上角歌词卡的三行窗口 + 换行上滑 + 当前行跑马灯。
//
// 数据仍是车机推来的「当前行 / 下一行」，仪表自己在本地补出「上一行」：
//   - 只有「前进一行」（新当前 == 旧下一行）才做 220ms 上滑；
//   - 跳行/回退/换歌直接切换，不做过场（否则会从很远的旧行一路滑，像故障）；
//   - 当前行超过限宽时跑马灯：先停 600ms，再按 40px/s 左移，行尾留 48px 空白后循环。
//
// 这部分只做纯计算，绘制在 paint.go；单测可直接用假时间断言。

import (
	"math"
	"strings"
	"time"
)

const (
	lyricRollMs       = 220 * time.Millisecond
	lyricMarqueePause = 600 * time.Millisecond
	lyricMarqueeSpeed = 40.0 // px/s
	lyricMarqueeGap   = 48.0
)

type lyricRollState struct {
	title, prev, cur, next string
	lineStart              time.Time
	animStart              time.Time
	animating              bool
	from                   [3]string // 动画起点：prev/cur/next
	to                     [3]string // 动画终点：prev/cur/next
}

var lyrRoll lyricRollState

func resetLyricRoll() { lyrRoll = lyricRollState{} }

// updateLyricRoll 推进状态；返回动画进度 at（0..1）和是否处于过场。
func updateLyricRoll(cur, next, title string, now time.Time) (float64, bool) {
	cur = strings.TrimSpace(cur)
	next = strings.TrimSpace(next)
	title = strings.TrimSpace(title)
	r := &lyrRoll

	if cur == "" {
		*r = lyricRollState{title: title, lineStart: now}
		return 1, false
	}
	if r.title != title || r.cur == "" {
		*r = lyricRollState{title: title, prev: "", cur: cur, next: next, lineStart: now}
		return 1, false
	}
	// 动画中：只等它走完；期间新行到达就结束旧动画、按静态态接收新行。
	if r.animating {
		at := float64(now.Sub(r.animStart)) / float64(lyricRollMs)
		if at < 1 {
			return at, true
		}
		r.prev, r.cur, r.next = r.to[0], r.to[1], r.to[2]
		r.animating = false
		r.lineStart = now
	}
	if cur == r.cur {
		// 连续两句歌词相同（A,A → A,B）时当前行不变，但下一行变了：
		// 必须刷新 next，否则预览会一直停在旧的 A，且下一步 B 前进也识别不出来。
		if next != r.next {
			r.next = next
		}
		return 1, false
	}
	if cur == r.next && r.next != "" {
		// 前进一行：旧三行整体上移一行，新「下一行」从下方进入。
		r.from = [3]string{r.prev, r.cur, r.next}
		r.to = [3]string{r.cur, r.next, next}
		r.animStart = now
		r.animating = true
		return 0, true
	}
	// 跳行/回退：直接切换。
	r.prev, r.cur, r.next = r.cur, cur, next
	r.lineStart = now
	return 1, false
}

// updateLyricRollStatic 关闭滚动时的状态推进：只做行切换，不产生 220ms 过场。
func updateLyricRollStatic(cur, next, title string, now time.Time) {
	cur = strings.TrimSpace(cur)
	next = strings.TrimSpace(next)
	title = strings.TrimSpace(title)
	r := &lyrRoll
	if title != r.title || r.cur == "" {
		*r = lyricRollState{title: title, cur: cur, next: next, lineStart: now}
		return
	}
	if cur != r.cur {
		r.prev, r.cur, r.next = r.cur, cur, next
		r.lineStart = now
		r.animating = false
		return
	}
	r.next = next
}

// lyricRows 返回本帧要画的行（最多 4 行：动画期旧三行 + 新下一行）。
// 每行的角色用 idx 表示：-1=旧上一行(动画中，画完即走)，0=上一行，1=当前行，2=下一行。
type lyricDrawRow struct {
	text string
	role int
	yAt  float64 // 相对三行窗口顶部的偏移（未乘 pitch）
	live bool
}

func lyricRows(at float64, anim bool) []lyricDrawRow {
	r := lyrRoll
	if !anim {
		return []lyricDrawRow{
			{r.prev, 0, 0, r.prev != ""},
			{r.cur, 1, 1, r.cur != ""},
			{r.next, 2, 2, r.next != ""},
		}
	}
	// 旧行整体上移 at 行；新下一行从底部 +（1-at）行进入。
	// at=1 时：旧 cur 落在上一行、旧 next 落在当前行、新 next 落在下一行。
	rows := []lyricDrawRow{
		{r.from[0], -1, -at, r.from[0] != ""},
		{r.from[1], 0, 1 - at, r.from[1] != ""},
		{r.from[2], 1, 2 - at, r.from[2] != ""},
		{r.to[2], 2, 3 - at, r.to[2] != ""},
	}
	return rows
}

// lyricMarqueeOffset 当前行的水平偏移（像素，>=0 向左）。
// 未超宽返回 0；超宽时前 pause 不动，然后匀速左移，到行尾+gap 后循环。
func lyricMarqueeOffset(textW, maxW float64, lineStart, now time.Time) float64 {
	if textW <= maxW || lineStart.IsZero() {
		return 0
	}
	el := now.Sub(lineStart)
	if el < lyricMarqueePause {
		return 0
	}
	span := textW - maxW + lyricMarqueeGap
	if span <= 1 {
		return 0
	}
	x := float64(el-lyricMarqueePause) / float64(time.Second) * lyricMarqueeSpeed
	// 循环：留一个 gap 的空白，然后回到行首。
	return math.Mod(x, span)
}
