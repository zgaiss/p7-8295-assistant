package main

import "sync/atomic"

// mapCornerMask 地图左侧两角（左上/左下）是否跟随「四角圆角遮罩」开关加圆角；
// paintFrame 每帧按 cfg.Features.cornerMask() 更新，mapblit 的 featherRow（linux）读取。
var mapCornerMask atomic.Bool

// 仪表四角 R 角遮罩：模拟实车屏幕面板的圆角（照片里白底模式下四角外侧是黑色边框）。
// 四角圆角外的像素涂黑；圆角边缘 4×4 超采样抗锯齿。
//
// 颜色用近黑 (0,0,8)（pack565 → 0x0001）：fb1 的像素值 0 是色键透明，正好透出底层
// 原厂 fb0，不能直接写纯黑 0；0x0001 在 565 里就是肉眼全黑。
// 夜间黑底模式：黑角与底色融合几乎无痕；白天浅底模式：呈现屏幕边框圆角，黑白两套都适配。

// cornerMaskR 四角圆角半径（像素）。按实车仪表照片估算：屏幕宽 1920 对应照片约 716px，
// 圆角约 14px → 40px。
const cornerMaskR = 40

// paintCornerMask 在画布四角画 R 角遮罩（放在 paintFrame 最后，盖在所有组件之上）。
func paintCornerMask(cv *canvas) {
	if cv.img == nil {
		return
	}
	const W, H = frameW, frameH
	const R = float64(cornerMaskR)
	const r2 = R * R
	px := cv.img.Pix
	// 四个角的圆心（连续像素坐标：TL 圆与 x=R、y=R 相切）
	type corner struct {
		x0, y0 int // 该角遮罩矩形左上角（像素下标）
		cx, cy float64
	}
	corners := [4]corner{
		{0, 0, R, R},
		{W - cornerMaskR, 0, float64(W) - R, R},
		{0, H - cornerMaskR, R, float64(H) - R},
		{W - cornerMaskR, H - cornerMaskR, float64(W) - R, float64(H) - R},
	}
	for _, c := range corners {
		for y := c.y0; y < c.y0+cornerMaskR; y++ {
			for x := c.x0; x < c.x0+cornerMaskR; x++ {
				// 若整块像素都在圆内（距圆心最近的点仍在圆内）→ 不遮，跳过
				nx := c.cx
				if nx < float64(x) {
					nx = float64(x)
				}
				if nx > float64(x+1) {
					nx = float64(x + 1)
				}
				ny := c.cy
				if ny < float64(y) {
					ny = float64(y)
				}
				if ny > float64(y+1) {
					ny = float64(y + 1)
				}
				if (nx-c.cx)*(nx-c.cx)+(ny-c.cy)*(ny-c.cy) <= r2 {
					continue
				}
				// 4×4 超采样统计「落在圆外」的子采样点数
				cov := 0
				for sy := 0; sy < 4; sy++ {
					py := float64(y) + (float64(sy)+0.5)/4
					dy := py - c.cy
					for sx := 0; sx < 4; sx++ {
						pxc := float64(x) + (float64(sx)+0.5)/4
						dx := pxc - c.cx
						if dx*dx+dy*dy > r2 {
							cov++
						}
					}
				}
				if cov == 0 {
					continue
				}
				o := (y*W + x) * 4
				if cov == 16 {
					px[o] = 0
					px[o+1] = 0
					px[o+2] = 8
					px[o+3] = 0xFF
					continue
				}
				// 边缘抗锯齿：预乘黑色（rgb=0），alpha=覆盖率；blit 时与地图底/fb0 混色
				px[o] = 0
				px[o+1] = 0
				px[o+2] = 0
				px[o+3] = uint8(cov * 255 / 16)
			}
		}
		cv.markDirty(float64(c.x0), float64(c.y0),
			float64(c.x0+cornerMaskR), float64(c.y0+cornerMaskR))
	}
}
