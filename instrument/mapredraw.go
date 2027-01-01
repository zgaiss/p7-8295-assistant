package main

import (
	"sync"
	"sync/atomic"
)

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
	lum            int  // 夜间：亮像素阈值（lum >= lum 才直通）0..255
	dayLum         int  // 白天：暗像素阈值（lum <= dayLum 才直通）——白天原厂是浅底+深字
	dx, dy         int  // 显示平移（0,0=原位直通）：抠出的前景画到 (x0+dx, y0+dy)
	bluePick       bool // 只抠「蓝色车道指引块」：逐行取蓝色像素范围（含块内白箭头），
	// 不按亮度阈值，避免把旁边地图文字/图标一起平移走
}

// 直通区（2027-01-01 实车 bg 截图逐像素量取，夜/昼两份）：
//
//	夜间（底黑≈12）：顶条 亮像素≥30；状态条 亮像素≥40（WLTP 灰底≈55/数字≈200）；
//	                 转向卡 亮像素≥28（卡底≈42/字≈200）
//	白天（底浅≈230）：统一用暗像素阈值 216——白天原厂 UI 在浅底上：文字/图标 42~124，
//	                 WLTP 灰底标签框 (198,209,225) 亮度≈207（阈值 180 太严会丢掉这个框，
//	                 2027-01-01 实车反馈过），白天该区地图背景 219+ / 空底 230 → 216 不误取；
//	右上 OSD（音量等）：实车确认位置前先留空
var mapUiZones = []mapUiZone{
	{mapDstX0, 0, mapDstX1, 60, 30, 216, 0, 0, false},
	{1320, 655, mapDstX1, 715, 40, 216, 0, 0, false},
	// 导航转向卡（灰底引导箭头+距离路名，实测 1386..1723/77..166）：和下面蓝色车道块
	// 组成一组，实测组中心 1554.5 相对重绘地图中心 1577.5 偏左 23px → dx=+23 一起
	// 水平居中。下界 167 而不是 170（实物底边到 166）：否则会把蓝块顶部两行在原位
	// 又抠出来，右移后留下残影。
	{1370, 66, 1740, 167, 28, 216, 23, 0, false},
	// 蓝色车道指引（灰卡下方的蓝色车道块+车道箭头，实测 1503..1606/168..223）：
	// 块中心 1554.5 相对重绘地图中心 1577.5 偏左 23px → dx=+23 水平居中；
	// bluePick 只抠蓝块本体（含白箭头，按行取蓝范围），地图文字不跟着移。
	// 注意 helper 拷贝区固定为 (1470,164)-(1660,232)，x0/y0 不能改。
	{1470, 164, 1660, 232, 28, 216, 23, 0, true},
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

// mapUiZoneCache 一个直通区的扫描结果缓存（zone 局部 RGBA，非前景像素为 0）。
type mapUiZoneCache struct {
	pix                    []byte
	wrote                  bool
	minx, miny, maxx, maxy int
}

var (
	mapUiMu         sync.RWMutex
	mapUiBufs       [2][]mapUiZoneCache
	mapUiPub        int
	mapUiCacheReady bool
	mapUiCacheNight bool
	// mapUiScanActive/mapUiNight 由绘制侧更新，linux 后台扫描 goroutine 读取。
	mapUiScanActive atomic.Bool
	mapUiNight      atomic.Bool
)

// paintMapUi 把原厂右侧 UI 像素从 fb0 直通到画布（不透明），背景像素不写 →
// 由 blit 的透明字节写出地图底。夜间抠「亮像素」（黑底亮字），白天抠「暗像素」
// （浅底深字）——两套阈值，见 mapUiZones。
//
// fb0 是 uncached 显存，全量扫描 11 万像素在仪表上要几十毫秒（实测 50ms+），放在
// 主循环里会把每帧绘制拖慢。linux 下由后台 mapUiScanLoop 每 ~180ms 扫描一次写进
// 双缓冲缓存，这里只做一次小内存 replay（copy）；缓存未就绪/非 linux 时回落原来的
// 直接扫描（cv.bg 接口逐像素）。
func paintMapUi(cv *canvas, night bool) {
	if cv.img == nil {
		return
	}
	W := cv.img.Bounds().Dx()
	px := cv.img.Pix
	mapUiMu.RLock()
	if mapUiCacheReady && mapUiCacheNight == night {
		zones := mapUiBufs[mapUiPub]
		// 两遍：先画有平移的区（转向卡），再画原位区（顶条/状态条）——卡贴顶后顶条
		// 的 P 图标等要盖在卡上，不能丢。
		for pass := 0; pass < 2; pass++ {
			for i, z := range mapUiZones {
				shifted := z.dx != 0 || z.dy != 0
				if (pass == 0) != shifted {
					continue
				}
				zw := z.x1 - z.x0
				zh := z.y1 - z.y0
				if i >= len(zones) || zw <= 0 || zh <= 0 || len(zones[i].pix) < zw*zh*4 {
					continue
				}
				y1 := z.y1
				if y1 > frameH {
					y1 = frameH
				}
				if !shifted {
					// 原位区也只贴前景（a!=0）：顶条区要盖在平移过来的转向卡上，
					// 不能把透明像素写成 0 把卡片抹掉。
					zp := zones[i].pix
					for y := z.y0; y < y1; y++ {
						src := (y - z.y0) * zw * 4
						dst := (y*W + z.x0) * 4
						for xx := 0; xx < zw; xx++ {
							p := src + xx*4
							if zp[p+3] == 0 {
								continue
							}
							q := dst + xx*4
							px[q] = zp[p]
							px[q+1] = zp[p+1]
							px[q+2] = zp[p+2]
							px[q+3] = zp[p+3]
						}
					}
					if zones[i].wrote {
						cv.markDirty(float64(zones[i].minx), float64(zones[i].miny),
							float64(zones[i].maxx+1), float64(zones[i].maxy+1))
					}
					continue
				}
				// 平移区：只把前景（a!=0）贴到 (x0+dx, y0+dy)，透明部分不动；
				// 原位置不写 → blit 时该处露出地图底。允许目标 y 越出屏幕上沿（贴顶裁剪）。
				tx0, ty0 := z.x0+z.dx, z.y0+z.dy
				if tx0 < 0 || tx0+zw > W {
					continue
				}
				zp := zones[i].pix
				for y := z.y0; y < y1; y++ {
					dyy := ty0 + y - z.y0
					if dyy < 0 || dyy >= frameH {
						continue
					}
					src := (y - z.y0) * zw * 4
					dst := (dyy*W + tx0) * 4
					for xx := 0; xx < zw; xx++ {
						p := src + xx*4
						if zp[p+3] == 0 {
							continue
						}
						q := dst + xx*4
						px[q] = zp[p]
						px[q+1] = zp[p+1]
						px[q+2] = zp[p+2]
						px[q+3] = zp[p+3]
					}
				}
				if zones[i].wrote {
					cv.markDirty(float64(zones[i].minx+z.dx), float64(zones[i].miny+z.dy),
						float64(zones[i].maxx+1+z.dx), float64(zones[i].maxy+1+z.dy))
				}
			}
		}
		mapUiMu.RUnlock()
		return
	}
	mapUiMu.RUnlock()
	if cv.bg == nil {
		return
	}
	for _, z := range mapUiZones {
		if z.dx != 0 || z.dy != 0 {
			// 平移区只走后台缓存 replay（fallback 只会写回原位，短暂闪现旧位置）
			continue
		}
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
			cv.markDirty(float64(minx), float64(miny), float64(maxx+1), float64(maxy+1))
		}
	}
}

// mapSplitX 行级上屏时左半屏 UI 与右侧地图区的分界列（偶数、在 mapDstX0 前 1 列）。
// 左域 [0, mapSplitX) 走普通 blit、地图域 [mapSplitX, 1920) 走 blitWithMap /
// blitMapReady；两域列不重叠，左侧 UI 动一下不会把整行 1920 像素重扫一遍。
// mapDstX0=1235 是奇数，mapSplitX 取 1234：x=1234 本身不属于地图（透明/叠 UI）。
const mapSplitX = 1234

// mapBgReader 提供 fb0 背景像素（linux 下 *bgDev 满足）；成品帧工厂用它做左缘羽化。
type mapBgReader interface {
	rgbAt(x, y int) (uint8, uint8, uint8)
}

// featherMapPix 把地图帧左缘 mapFeatherW 列按 mapFeatherK 与 fb0 背景混色（原地）。
// 输出 = 地图色×k + fb0 同坐标色×(1-k)，等同于「左缘渐变透明、透出底下原厂画面」。
// 以前在 blitWithMap 每次上屏时逐像素算，2.25.27 移到成品帧工厂里预先算好。
func featherMapPix(pix []byte, bg mapBgReader) {
	if bg == nil || len(pix) < mapDstW*mapDstH*2 {
		return
	}
	for y := 0; y < mapDstH; y++ {
		base := y * mapDstW * 2
		for i := 0; i < mapFeatherW; i++ {
			k := int(mapFeatherK[i])
			if k >= 255 {
				continue
			}
			o := base + i*2
			v := uint16(pix[o]) | uint16(pix[o+1])<<8
			fr, fg, fb := bg.rgbAt(mapDstX0+i, y)
			mr := int(exp5[(v>>11)&0x1F])
			mg := int(exp6[(v>>5)&0x3F])
			mb := int(exp5[v&0x1F])
			r := uint8((mr*k + int(fr)*(255-k) + 127) / 255)
			g := uint8((mg*k + int(fg)*(255-k) + 127) / 255)
			bl := uint8((mb*k + int(fb)*(255-k) + 127) / 255)
			nv := pack565(r, g, bl)
			if nv == 0 {
				nv = 1
			}
			pix[o] = byte(nv)
			pix[o+1] = byte(nv >> 8)
		}
	}
}

// mapFeatherK 左缘羽化的 k 值（0..255）：0=完全底（fb0 透明观感），255=纯地图。
// smoothstep 曲线，x=0 起 0 → mapFeatherW 处 255。featherMapPix 里按 x 取用。
var mapFeatherK [mapFeatherW]uint8

func init() {
	for i := 0; i < mapFeatherW; i++ {
		t := float64(i) / float64(mapFeatherW)
		mapFeatherK[i] = uint8((t*t*(3-2*t))*255 + 0.5)
	}
}
