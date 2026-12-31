package main

// 渲染快路径等价性回归测试：
// SDF 圆角矩形内部快路径（roundRectInnerX）、dither565 查表、底图整帧表
// 都是"结果必须与逐像素慢路径一致"的优化，这里拿旧公式逐像素对照。

import (
	"image/color"
	"math"
	"testing"
)

// refBlendPx 旧版 blendPx（无全不透明快路径）
func refBlendPx(c *canvas, x, y int, col color.RGBA, a int) {
	if a <= 0 {
		return
	}
	if c.clipOn && (float64(x) < c.clip.x0 || float64(x) >= c.clip.x1 || float64(y) < c.clip.y0 || float64(y) >= c.clip.y1) {
		return
	}
	if a > 255 {
		a = 255
	}
	o := c.img.PixOffset(x, y)
	pr := int(col.R) * a / 255
	pg := int(col.G) * a / 255
	pb := int(col.B) * a / 255
	ia := 255 - a
	c.img.Pix[o] = uint8(pr + int(c.img.Pix[o])*ia/255)
	c.img.Pix[o+1] = uint8(pg + int(c.img.Pix[o+1])*ia/255)
	c.img.Pix[o+2] = uint8(pb + int(c.img.Pix[o+2])*ia/255)
	c.img.Pix[o+3] = uint8(a + int(c.img.Pix[o+3])*ia/255)
}

func refFillRoundRectAA(c *canvas, x0, y0, x1, y1, r float64, col color.RGBA) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	ix0, iy0 := int(math.Floor(x0-1)), int(math.Floor(y0-1))
	ix1, iy1 := int(math.Ceil(x1+1)), int(math.Ceil(y1+1))
	b := c.img.Bounds()
	ca := int(col.A)
	for y := iy0; y <= iy1; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		for x := ix0; x <= ix1; x++ {
			if x < b.Min.X || x >= b.Max.X {
				continue
			}
			d := rrSDF(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, r)
			cov := 0.5 - d
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			refBlendPx(c, x, y, col, int(cov*float64(ca)))
		}
	}
}

func refFillRoundRectVGrad(c *canvas, x0, y0, x1, y1, r float64, top, bottom color.RGBA) {
	if x1 <= x0 || y1 <= y0 {
		return
	}
	ix0, iy0 := int(math.Floor(x0-1)), int(math.Floor(y0-1))
	ix1, iy1 := int(math.Ceil(x1+1)), int(math.Ceil(y1+1))
	b := c.img.Bounds()
	h := y1 - y0
	for y := iy0; y <= iy1; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		t := (float64(y) + 0.5 - y0) / h
		if t < 0 {
			t = 0
		} else if t > 1 {
			t = 1
		}
		col := color.RGBA{
			uint8(float64(top.R) + (float64(bottom.R)-float64(top.R))*t),
			uint8(float64(top.G) + (float64(bottom.G)-float64(top.G))*t),
			uint8(float64(top.B) + (float64(bottom.B)-float64(top.B))*t),
			uint8(float64(top.A) + (float64(bottom.A)-float64(top.A))*t),
		}
		ca := int(col.A)
		for x := ix0; x <= ix1; x++ {
			if x < b.Min.X || x >= b.Max.X {
				continue
			}
			d := rrSDF(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, r)
			cov := 0.5 - d
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			refBlendPx(c, x, y, col, int(cov*float64(ca)))
		}
	}
}

func refStrokeRoundRectAA(c *canvas, x0, y0, x1, y1, r, w float64, col color.RGBA) {
	if x1 <= x0 || y1 <= y0 || w <= 0 {
		return
	}
	ix0, iy0 := int(math.Floor(x0-1)), int(math.Floor(y0-1))
	ix1, iy1 := int(math.Ceil(x1+1)), int(math.Ceil(y1+1))
	b := c.img.Bounds()
	ca := int(col.A)
	for y := iy0; y <= iy1; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		for x := ix0; x <= ix1; x++ {
			if x < b.Min.X || x >= b.Max.X {
				continue
			}
			d := rrSDF(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, r)
			cov := math.Min(-d, d+w) + 0.5
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			refBlendPx(c, x, y, col, int(cov*float64(ca)))
		}
	}
}

// refFillRoundRectBgAA 旧版实现（逐行预插值 + 逐像素 SDF；插值用 g.at，与旧公式等价）
func refFillRoundRectBgAA(c *canvas, x0, y0, x1, y1, r float64, g *bgGrid) {
	ix0, iy0 := int(math.Floor(x0-1)), int(math.Floor(y0-1))
	ix1, iy1 := int(math.Ceil(x1+1)), int(math.Ceil(y1+1))
	b := c.img.Bounds()
	ix0 = maxInt(ix0, b.Min.X)
	iy0 = maxInt(iy0, b.Min.Y)
	ix1 = minInt(ix1, b.Max.X-1)
	iy1 = minInt(iy1, b.Max.Y-1)
	for y := iy0; y <= iy1; y++ {
		for x := ix0; x <= ix1; x++ {
			d := rrSDF(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, r)
			cov := 0.5 - d
			if cov <= 0 {
				continue
			}
			if cov > 1 {
				cov = 1
			}
			pr, pg, pb, ok := bgAAAt(g, x, y)
			if !ok {
				continue
			}
			px := color.RGBA{R: pr, G: pg, B: pb, A: 255}
			if cov >= 0.999 {
				px = dither565(px, x, y)
			}
			refBlendPx(c, x, y, px, int(cov*255))
		}
	}
}

var equivRects = []struct{ x0, y0, x1, y1, r float64 }{
	{100, 80, 300, 220, 14},
	{40.3, 33.7, 260.6, 180.2, 0},
	{500, 60, 560, 120, 30}, // 圆（r=宽/2）
	{1000, 300, 1400, 700, 1.5},
	{200, 200, 240, 204, 2}, // 极扁
	{10, 10, 30, 28, 50},    // r 超过半宽（rrSDF 截断）
}

func cmpCanvas(t *testing.T, name string, a, b *canvas) {
	t.Helper()
	if len(a.img.Pix) != len(b.img.Pix) {
		t.Fatalf("%s: pix 长度不一致", name)
	}
	for i := range a.img.Pix {
		if a.img.Pix[i] != b.img.Pix[i] {
			y := i / (a.img.Bounds().Dx() * 4)
			x := (i % (a.img.Bounds().Dx() * 4)) / 4
			t.Fatalf("%s: 像素差异 at (%d,%d) 偏移%d 新=%d 旧=%d", name, x, y, i%4, a.img.Pix[i], b.img.Pix[i])
		}
	}
}

func TestRenderFastPathFillEquiv(t *testing.T) {
	col := color.RGBA{200, 120, 40, 200}
	opaque := color.RGBA{30, 60, 90, 255}
	for i, rc := range equivRects {
		c1, c2 := newCanvas(), newCanvas()
		// 先垫一层半透明底色，确保混合语义也一致
		c1.fillRoundRectVGrad(0, 0, 400, 300, 8, color.RGBA{10, 20, 30, 128}, color.RGBA{90, 100, 110, 128})
		c2.fillRoundRectVGrad(0, 0, 400, 300, 8, color.RGBA{10, 20, 30, 128}, color.RGBA{90, 100, 110, 128})
		c1.fillRoundRectAA(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, col)
		refFillRoundRectAA(c2, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, col)
		cmpCanvas(t, "fillAA-"+itoa(i), c1, c2)

		c1b, c2b := newCanvas(), newCanvas()
		c1b.fillRoundRectAA(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, opaque)
		refFillRoundRectAA(c2b, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, opaque)
		cmpCanvas(t, "fillAA-opaque-"+itoa(i), c1b, c2b)
	}
}

func TestRenderFastPathVGradEquiv(t *testing.T) {
	top := color.RGBA{200, 120, 40, 230}
	bot := color.RGBA{20, 40, 200, 100}
	for i, rc := range equivRects {
		c1, c2 := newCanvas(), newCanvas()
		c1.fillRect(0, 0, 400, 300, color.RGBA{50, 50, 50, 255})
		c2.fillRect(0, 0, 400, 300, color.RGBA{50, 50, 50, 255})
		c1.fillRoundRectVGrad(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, top, bot)
		refFillRoundRectVGrad(c2, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, top, bot)
		cmpCanvas(t, "vgrad-"+itoa(i), c1, c2)
	}
}

func TestRenderFastPathStrokeEquiv(t *testing.T) {
	col := color.RGBA{220, 200, 40, 180}
	for i, rc := range equivRects {
		for _, w := range []float64{0.7, 1, 2.5, 6} {
			c1, c2 := newCanvas(), newCanvas()
			c1.fillRect(0, 0, 400, 300, color.RGBA{50, 50, 50, 255})
			c2.fillRect(0, 0, 400, 300, color.RGBA{50, 50, 50, 255})
			c1.strokeRoundRectAA(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, w, col)
			refStrokeRoundRectAA(c2, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, w, col)
			cmpCanvas(t, "stroke-"+itoa(i), c1, c2)
		}
	}
}

func TestRenderFastPathClipEquiv(t *testing.T) {
	rc := equivRects[0]
	col := color.RGBA{200, 120, 40, 200}
	c1, c2 := newCanvas(), newCanvas()
	c1.setClip(120, 100, 260, 180)
	c2.setClip(120, 100, 260, 180)
	c1.fillRoundRectAA(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, col)
	c1.strokeRoundRectAA(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, 3, col)
	refFillRoundRectAA(c2, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, col)
	refStrokeRoundRectAA(c2, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, 3, col)
	cmpCanvas(t, "clip", c1, c2)
}

func TestRenderFastPathBgAAEquiv(t *testing.T) {
	// 造一张小底图色值表（8×6），避免依赖内嵌真实数据
	g := &bgGrid{w: 8, h: 6, rgb: make([]byte, 8*6*3)}
	for i := range g.rgb {
		g.rgb[i] = byte((i*37 + 11) % 256)
	}
	for i, rc := range equivRects {
		c1, c2 := newCanvas(), newCanvas()
		c1.fillRect(0, 0, 600, 400, color.RGBA{50, 70, 90, 255})
		c2.fillRect(0, 0, 600, 400, color.RGBA{50, 70, 90, 255})
		if !c1.fillRoundRectBgAA(rc.x0, rc.y0, rc.x1, rc.y1, rc.r, g) {
			t.Fatalf("fillRoundRectBgAA 返回 false")
		}
		refFillRoundRectBgAA(c2, rc.x0, rc.y0, rc.x1, rc.y1, rc.r, g)
		cmpCanvas(t, "bgAA-"+itoa(i), c1, c2)
	}
}

// TestDitherTableEquiv 查表抖动结果必须与原浮点公式完全一致
func TestDitherTableEquiv(t *testing.T) {
	for b := 0; b < 64; b++ {
		tv := (float64(b) + 0.5) / 64.0
		for v := 0; v < 256; v++ {
			if got, want := ditherTbl5[b][v], ditherChan(uint8(v), code5[:], exp5[:], step5, tv); got != want {
				t.Fatalf("ditherTbl5[%d][%d]=%d want %d", b, v, got, want)
			}
			if got, want := ditherTbl6[b][v], ditherChan(uint8(v), code6[:], exp6[:], step6, tv); got != want {
				t.Fatalf("ditherTbl6[%d][%d]=%d want %d", b, v, got, want)
			}
		}
	}
	// dither565 与表查一致
	c := color.RGBA{123, 45, 201, 255}
	cc := dither565(c, 13, 7)
	if cc.R != ditherTbl5[bayer8[(7&7)*8+(13&7)]][123] || cc.G != ditherTbl6[bayer8[(7&7)*8+(13&7)]][45] || cc.B != ditherTbl5[bayer8[(7&7)*8+(13&7)]][201] {
		t.Fatalf("dither565 与表不一致: %+v", cc)
	}
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return string(rune('0'+i/10)) + string(rune('0'+i%10))
}
