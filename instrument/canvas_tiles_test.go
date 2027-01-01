package main

import (
	"testing"

	"image/color"
)

// 回归测试：2.25.29 修复「关掉开关后组件残留/挂 D 档后胎压残留」。
// beginFrame 清掉上一帧绘制的区域后，必须把这些区域继续留在本帧 diff 比较集
// （tiles）里，否则上屏侧会跳过这些行，fb1 上残留上一帧画面。
func TestCanvasTileResidualClearedInDiffSet(t *testing.T) {
	cv := newCanvas()
	// 第 1 帧：画一个 40x20 的实心块（P 档胎压/性能窗）
	cv.beginFrame()
	cv.fillRect(100, 200, 140, 220, color.RGBA{200, 100, 50, 255})
	if cv.dirty.empty() {
		t.Fatal("fillRect 后 dirty 不应为空")
	}
	cv.commitFrame()

	// 第 2 帧：不再绘制该块（挂 D 档 / 关性能监控）
	cv.beginFrame()
	// 画布像素应被清成透明
	for y := 200; y < 220; y++ {
		o := cv.img.PixOffset(100, y)
		if cv.img.Pix[o] != 0 || cv.img.Pix[o+3] != 0 {
			t.Fatalf("beginFrame 后像素未清空 y=%d: %v", y, cv.img.Pix[o:o+4])
		}
	}
	// 清除区域必须仍在本帧比较集里（这样 blitDiff 才能发现变化并刷上屏）
	for y := 200; y < 220; y++ {
		if cv.tiles[y][0] == 0 && cv.tiles[y][1] == 0 {
			t.Fatalf("y=%d: 被清除区域未进入 diff 比较集 tiles", y)
		}
	}
	// 本帧没画东西，drawnTiles 应为空
	if cv.drawnTiles[205][1] != 0 {
		t.Fatal("drawnTiles 不应包含被清除区域")
	}
	cv.commitFrame()
	// 下一帧 prevTiles 为空（被清掉的区域已成透明，不再重复清）
	for y := 200; y < 220; y++ {
		if cv.prevTiles[y][0] != 0 || cv.prevTiles[y][1] != 0 {
			t.Fatalf("y=%d: 已清除区域不应留在 prevTiles", y)
		}
	}
}

// markDirty 的 tile 标记应比 bbox 略大（防绘制像素超出 bbox 1~2px 时漏标）。
func TestCanvasMarkDirtyTileMargin(t *testing.T) {
	cv := newCanvas()
	cv.beginFrame()
	cv.markDirty(64, 64, 66, 66) // 只覆盖 tile 4 的一小块
	if cv.tiles[64][0] == 0 {
		t.Fatal("64,64 所在行应被标记")
	}
	// 相邻 tile（左 tile 3 与右 tile 5）也应被保守标记
	if cv.tiles[64][0]&(1<<3) == 0 || cv.tiles[64][0]&(1<<5) == 0 {
		t.Fatalf("相邻 tile 未保守标记: %#x", cv.tiles[64][0])
	}
}
