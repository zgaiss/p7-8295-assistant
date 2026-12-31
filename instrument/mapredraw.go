package main

// 地图卡片整块重绘：原厂右侧卡片选中「地图」(0) 且开关打开时，
// 把 ECluster 的 660×660 小地图帧等比 cover 铺满屏幕右侧整块
// (1235,0)-(1920,720)，再把原厂叠在右侧的 UI 从 fb0 原位「抠亮像素直通」
// 叠回来；我们自己的组件（导航卡/动态续航/海拔/底部数据行等）照常画在最上层。
//
// 为什么原厂 UI 用「抠亮像素直通」而不是自绘：
//   - 位置、字号、图标、配色 100% 原厂（样式位置高度还原）；
//   - 电量/续航数值（含 WLTP/NEDC 切换）、时间、警示灯、音量 OSD 等状态
//     自动跟随原厂 fb0，不需要再各接一套数据源；
//   - 原厂 fb0 在这些区域的背景是黑/极暗（m_ui 卡外也是暗色地图），用亮度
//     阈值就能把元素抠出来，背景不写 → 新地图从透明处透出来。
//
// 直通后的叠放次序（fb1 合成顺序）：
//   地图底（blit 的透明像素写 mapPix） → 本文件画的直通 UI（canvas）→
//   paintFrame 其余组件（canvas）→ blit 上屏。

type mapUiZone struct {
	x0, y0, x1, y1 int
	lum            int // 夜间：亮像素阈值（lum >= lum 才直通）0..255
	dayLum         int // 白天：暗像素阈值（lum <= dayLum 才直通）——白天原厂是浅底+深字
}

// 直通区（2027-01-01 实车 bg 截图逐像素量取，夜/昼两份）：
//   夜间（底黑≈12）：顶条 亮像素≥30；状态条 亮像素≥40（WLTP 灰底≈55/数字≈200）；
//                    转向卡 亮像素≥28（卡底≈42/字≈200）
//   白天（底浅≈230）：统一用暗像素阈值 216——白天原厂 UI 在浅底上：文字/图标 42~124，
//                    WLTP 灰底标签框 (198,209,225) 亮度≈207（阈值 180 太严会丢掉这个框，
//                    2027-01-01 实车反馈过），白天该区地图背景 219+ / 空底 230 → 216 不误取；
//   右上 OSD（音量等）：实车确认位置前先留空
var mapUiZones = []mapUiZone{
	{mapDstX0, 0, mapDstX1, 60, 30, 216},
	{1320, 655, mapDstX1, 715, 40, 216},
	{1370, 66, 1740, 170, 28, 216},
}

// mapDstRect 地图铺放矩形（屏幕坐标）。
func mapDstRect() rect {
	return rect{mapDstX0, mapDstY0, mapDstX1, mapDstY1}
}

// mapRedrawWanted 原厂右侧卡片是否正选中「地图」且开关已开。
// 不判断开关：调用方自己合（paintFrame 里用 mapRedrawWanted(cfg,s)）。
func mapRedrawWanted(cfg Config, s snapshot) bool {
	return cfg.Features.MapRedraw && s.cards.known() && s.cards.R == cardNav
}

// paintMapUi 把原厂右侧 UI 像素从 fb0 直通到画布（不透明），背景像素不写 →
// 由 blit 的透明字节写出地图底。夜间抠「亮像素」（黑底亮字），白天抠「暗像素」
// （浅底深字）——两套阈值，见 mapUiZones。
//
// fb0 是 32bpp mmap 内存：linux 下由 bgFastScan 直接按下标读（cv.bg.at 每像素
// 一次接口调用+边界检查，11 万像素在仪表 CPU 上要上百毫秒）；非 linux 或拿不到
// 内存时回落接口逐像素。
func paintMapUi(cv *canvas, night bool) {
	if cv.img == nil || cv.bg == nil {
		return
	}
	W := cv.img.Bounds().Dx()
	px := cv.img.Pix
	for _, z := range mapUiZones {
		thr, dark := z.lum, false
		if !night {
			thr, dark = z.dayLum, true
		}
		minx, miny, maxx, maxy, wrote, fast := bgFastScan(cv.bg, z, W, px, thr, dark)
		if !fast {
			minx, miny, maxx, maxy = z.x1, z.y1, z.x0, z.y0
			for y := z.y0; y < z.y1 && y < frameH; y++ {
				base := y * W
				for x := z.x0; x < z.x1 && x < frameW; x++ {
					r, g, b, ok := cv.bg.at(x, y)
					if !ok {
						continue
					}
					lm := (int(r)*299 + int(g)*587 + int(b)*114) / 1000
					if dark {
						if lm > thr {
							continue
						}
					} else if lm < thr {
						continue
					}
					o := (base + x) * 4
					px[o] = r
					px[o+1] = g
					px[o+2] = b
					px[o+3] = 0xFF
					wrote = true
					if x < minx {
						minx = x
					}
					if x > maxx {
						maxx = x
					}
					if y < miny {
						miny = y
					}
					if y > maxy {
						maxy = y
					}
				}
			}
		}
		if wrote {
			cv.dirty.add(float64(minx), float64(miny), float64(maxx+1), float64(maxy+1))
		}
	}
}

// mapFeatherK 左缘羽化的 k 值（0..255）：0=完全底（fb0 透明观感），255=纯地图。
// smoothstep 曲线，x=0 起 0 → mapFeatherW 处 255。blitWithMap 里按 x 取用。
var mapFeatherK [mapFeatherW]uint8

func init() {
	for i := 0; i < mapFeatherW; i++ {
		t := float64(i) / float64(mapFeatherW)
		mapFeatherK[i] = uint8((t*t*(3-2*t))*255 + 0.5)
	}
}
