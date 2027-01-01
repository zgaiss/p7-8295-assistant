package main

// 原厂导航小地图帧源：仪表 ECluster 环形缓冲（/dev/shm/carservice/ECluster）。
//
// 格式来自 P7 SHOW《仪表小地图抓取技术文档 v2.3.1》，2027-01-01 在本机实测核对：
//   - 0x008 seq(u32)、0x010 ringSize(u32)、0x014 w(u32 写入字节计数)
//   - 数据环从 BASE=868 开始，当前位置 = BASE + (w % ringSize)
//   - 记录头 16 字节：[u1][u2=0xaaaa0003][u3][u4=负载长]，u1 = u4 + 12；
//     u3 = 0x4170a61d 为 660×660 JPEG 小地图（文档正文写的 0x416fa61d 是笔误，
//     真正的特征字节序列是 03 00 aa aa 1d a6 70 41）
//   - 车机 montecarlo MiniMapService 渲染、carservice 转发，约 5fps 持续写入，
//     与车机前台是否显示地图无关
//
// 只读这个文件，不碰 fb0/fb1。帧解码/缩放放在后台 goroutine，主绘制循环只
// 原子取最新一帧（5fps 的 660×660 JPEG 解码在仪表 CPU 上不便宜，不能卡住 UI）。

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ecPath        = "/dev/shm/carservice/ECluster"
	ecBase        = 868
	ecRingOff     = 16
	ecWOff        = 20
	ecRecTypeJpeg = 0x4170a61d
	ecRingDefault = 4194304
	ecWinDefault  = 96 * 1024
)

// 地图铺放目标：屏幕右侧整块（顶到屏幕顶、右到屏幕右缘、下到屏幕底）。
// 原厂小地图在 fb0 只占 (1235,60) 660×568（底部 92 行被原厂状态条压住），
// 这里用 ECluster 的完整 660×660 帧等比放大「盖满（cover）」整块。
const (
	mapDstX0 = 1235
	mapDstY0 = 0
	mapDstX1 = 1920
	mapDstY1 = 720
	mapDstW  = mapDstX1 - mapDstX0
	mapDstH  = mapDstY1 - mapDstY0
)

// mapFeatherW 地图左缘平滑渐隐宽度（px）。2.25.43 起收窄到 32px 并改为真 alpha
// 混色（mapblit 的 featherRow：地图色×k + 当前 fb0×(1-k)，smoothstep 0→255）：
// 之前 112px 的 Bayer 抖动点阵在浅色底上像颗粒，改成窄平滑渐变更干净。
// 圆角模式（四角圆角遮罩开）时同一渐隐带再叠左上/左下 R=40 圆角。
const mapFeatherW = 32

// mapFrame 一帧已缩放、已打包成 RGB565（与 fb1 同格式）的成品像素。
// 2.25.27 起左缘羽化也在后台工厂里预先混好（见 featherMapPix），主循环上屏
// 直接贴图即可，不再逐像素算羽化。
type mapFrame struct {
	seq uint64 // 递增帧号（只在成功解出新帧时变）
	pix []byte // mapDstW * mapDstH * 2 字节，行优先小端，已含左缘羽化
}

var ecMapCur atomic.Pointer[mapFrame]

// ecMapLatest 返回最新一帧（无则 nil）。
func ecMapLatest() *mapFrame { return ecMapCur.Load() }

// ---- 成品帧队列（地图帧工厂 → 主循环上屏）----
//
// 工厂线程每解好一帧就压进队列；主循环按上屏节拍取一帧。队列只保留最近
// mapQueueCap 帧，满了丢最旧的（不积压延迟）。上屏前先攒 mapQueueDelay 帧
// 再开始吐，起到抖动缓冲作用：
//
//	mapQueueDelay=0：来一帧上一帧（延迟最小）
//	mapQueueDelay=1：滞后 1 帧（约 280ms）
//	mapQueueDelay=2：滞后 2 帧（约 560ms，需 mapQueueCap>=3）
//
// 羽化后的成品帧一帧 685×720×2 ≈ 0.94MB，cap=3 最多多占约 2.8MB。
const (
	mapQueueCap    = 3
	mapQueueDelay  = 1
	mapHeadMaxWait = 600 * time.Millisecond
)

type mapQEntry struct {
	fr *mapFrame
	at time.Time
}

var ecMapQ struct {
	sync.Mutex
	items []mapQEntry
}

// ecMapPush 工厂压入一帧成品帧；满员丢最旧。
func ecMapPush(fr *mapFrame) {
	if fr == nil {
		return
	}
	ecMapQ.Lock()
	if len(ecMapQ.items) >= mapQueueCap {
		copy(ecMapQ.items, ecMapQ.items[1:])
		ecMapQ.items = ecMapQ.items[:len(ecMapQ.items)-1]
	}
	ecMapQ.items = append(ecMapQ.items, mapQEntry{fr: fr, at: time.Now()})
	ecMapQ.Unlock()
}

// ecMapPop 取一帧待上屏。immediate=true 时忽略延迟直接取最新一帧并丢弃积压
// （刚打开地图/切卡回来，别播一肚子旧帧）；immediate=false 时按 mapQueueDelay
// 节拍取队首（保留缓冲帧，超时兜底）。
func ecMapPop(immediate bool) *mapFrame {
	ecMapQ.Lock()
	defer ecMapQ.Unlock()
	n := len(ecMapQ.items)
	if n == 0 {
		return nil
	}
	if immediate {
		fr := ecMapQ.items[n-1].fr
		for i := range ecMapQ.items {
			ecMapQ.items[i] = mapQEntry{}
		}
		ecMapQ.items = ecMapQ.items[:0]
		return fr
	}
	if n <= mapQueueDelay && time.Since(ecMapQ.items[0].at) < mapHeadMaxWait {
		return nil
	}
	fr := ecMapQ.items[0].fr
	copy(ecMapQ.items, ecMapQ.items[1:])
	ecMapQ.items = ecMapQ.items[:n-1]
	return fr
}

// ecMapDropQueue 清空待上屏队列（切卡/关闭地图重绘时丢弃旧帧，避免回放旧画面）。
func ecMapDropQueue() {
	ecMapQ.Lock()
	for i := range ecMapQ.items {
		ecMapQ.items[i] = mapQEntry{}
	}
	ecMapQ.items = ecMapQ.items[:0]
	ecMapQ.Unlock()
}

// ecMapActive 地图重绘是否处于需要出帧的状态（开关开 + 右卡在地图 + 非充电页/
// 倒挡）。不活跃时工厂不解码、不占 CPU：以前不管地图开没开都一直在解码
// 660×660 JPEG，白吃一个核。
var ecMapActive atomic.Bool

// ecMapLastAt 最近一次产出新地图帧（seq 递增）的 UnixMilli。
// 用于判断 ECluster 源是否还在更新：原厂 fb0 画面变了而源停更时退出重绘、让回原厂。
var ecMapLastAt atomic.Int64

// ecMapLoop 后台持续读环缓冲；有新帧就解码+缩放+发布。
// ecMapLoop 地图帧后台生产：优先走硬件链路（p7maphw：VPU 硬解 JPEG + G2D 出 565 帧），
// 不可用/失败时回落原来的软件解码（ECluster JPEG → Go 解码缩放 + 羽化）。
func ecMapLoop() {
	if ecMapLoopHW() {
		return
	}
	ecMapLoopSW()
}

func ecMapLoopSW() {
	lg := dbgLog() // 写 /data/p7assist/log/hud.log（log.Printf 默认 stderr 在仪表上看不到）
	// 开机早期 daemon 常比 ECluster/carservice 先起，/dev/shm/carservice/ECluster 还没建出来；
	// 以前这里打不开就直接 return，导致整个开机周期地图重绘都不可用（2027-01-01 实车踩到：
	// 冷启动后开「地图重绘」没反应，日志只有启动时一行「打不开…不可用」）。
	// 现在改成「打不开就每 2 秒重试」，读失败（文件被重建/移除）也关掉重找。
	var f *os.File
	openLogAt := time.Time{}
	open := func() bool {
		nf, err := os.Open(ecPath)
		if err != nil {
			if time.Since(openLogAt) > 30*time.Second { // 日志节流：最多 30 秒一行
				openLogAt = time.Now()
				lg.Printf("ecmap: 打不开 %s（%v），每 2s 重试", ecPath, err)
			}
			return false
		}
		f = nf
		openLogAt = time.Time{}
		lg.Printf("ecmap: 已打开 %s", ecPath)
		return true
	}
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var lastW uint32
	var seq uint64
	failN := 0
	var lastDec time.Time
	var decN, decWin int
	var decSumMs int64
	decStatAt := time.Now()
	head := make([]byte, 24)
	for {
		time.Sleep(60 * time.Millisecond)
		if !ecMapActive.Load() {
			// 地图卡片没在显示：不解码、不占 CPU（旧实现不管开没开都每 280ms 解一帧）。
			if f != nil {
				f.Close()
				f = nil
			}
			lastW = 0
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if f == nil {
			if !open() {
				time.Sleep(2 * time.Second)
				continue
			}
		}
		if _, err := f.ReadAt(head, 0); err != nil {
			// 文件被删除/重建：关掉，下一拍重新打开
			f.Close()
			f = nil
			continue
		}
		w := binary.LittleEndian.Uint32(head[ecWOff:])
		if w == lastW {
			continue
		}
		lastW = w
		// 限频：660×660 JPEG 解码+缩放很吃 CPU（i.MX6 上还同跑 ECluster/carservice，
		// 实测开图后系统 load 飙高、主循环掉到 2fps 左右）。原厂小地图 5fps，我们
		// 最多约每 280ms 解一帧（≈2.5fps）；还没到窗口就跳过（lastW 已更新，w 再
		// 变化会再进来，到窗口后取当时最新的一帧）。
		if !lastDec.IsZero() && time.Since(lastDec) < 280*time.Millisecond {
			continue
		}
		ring := int64(binary.LittleEndian.Uint32(head[ecRingOff:]))
		if ring < 1<<20 {
			ring = ecRingDefault
		}
		jpg := ecGrabLatest(f, ring, w)
		if jpg == nil {
			failN++
			if failN == 1 || failN%300 == 0 {
				lg.Printf("ecmap: 环里没有找到 JPEG 帧（w=%d fail=%d）", w, failN)
			}
			continue
		}
		failN = 0
		t0 := time.Now()
		pix := ecDecode565(jpg)
		if pix == nil {
			continue
		}
		decMs := time.Since(t0).Milliseconds()
		lastDec = time.Now()
		decN++
		decSumMs += decMs
		decWin++
		if time.Since(decStatAt) > 5*time.Second {
			lg.Printf("ecmap: 近 5s 解码 %d 帧，平均 %dms/帧（本次 %dms）", decWin, decSumMs/int64(decWin), decMs)
			decWin, decSumMs, decStatAt = 0, 0, time.Now()
		}
		if !ecMapActive.Load() { // 解码期间被关掉：不发布旧帧
			continue
		}
		seq++
		fr := &mapFrame{seq: seq, pix: pix}
		ecMapCur.Store(fr)
		ecMapPush(fr)
		ecMapLastAt.Store(time.Now().UnixMilli())
	}
}

// ecGrabLatest 从环形缓冲里回溯找最新一条 JPEG 小地图记录。
func ecGrabLatest(f *os.File, ring int64, w uint32) []byte {
	wpos := int64(w % uint32(ring))
	for _, winN := range []int{ecWinDefault, 256 << 10, 512 << 10} {
		if int64(winN) > ring {
			winN = int(ring)
		}
		start := wpos - int64(winN)
		if start < 0 {
			start += ring
		}
		win, err := ecRingRead(f, ring, start, winN)
		if err != nil {
			return nil
		}
		pat := []byte{0x03, 0x00, 0xaa, 0xaa, 0x1d, 0xa6, 0x70, 0x41}
		idx := bytes.LastIndex(win, pat)
		for idx >= 4 && idx+12 <= len(win) {
			u1 := binary.LittleEndian.Uint32(win[idx-4:])
			u3 := binary.LittleEndian.Uint32(win[idx+4:])
			u4 := binary.LittleEndian.Uint32(win[idx+8:])
			if u3 == ecRecTypeJpeg && u1 == u4+12 && u4 > 1024 && u4 < 1<<20 {
				payload, err := ecRingRead(f, ring, start+int64(idx)+12, int(u4))
				if err == nil && len(payload) >= 3 && payload[0] == 0xFF && payload[1] == 0xD8 {
					return payload
				}
			}
			idx = bytes.LastIndex(win[:idx], pat)
		}
	}
	return nil
}

// ecRingRead 从环内偏移 off 读 n 字节（自动回绕）。
func ecRingRead(f *os.File, ring int64, off int64, n int) ([]byte, error) {
	out := make([]byte, 0, n)
	for len(out) < n {
		off %= ring
		if off < 0 {
			off += ring
		}
		seg := ring - off
		if seg > int64(n-len(out)) {
			seg = int64(n - len(out))
		}
		buf := make([]byte, seg)
		if _, err := f.ReadAt(buf, ecBase+off); err != nil {
			return nil, err
		}
		out = append(out, buf...)
		off += seg
	}
	return out, nil
}

// ecDecode565 解码 660×660 JPEG 并等比 cover 缩放到 mapDst，打包成 RGB565。
//
// 采样：Y 做双线性（放大 ~9% 时路名文字比最近邻干净），CbCr 最近邻（4:2:0 本来
// 就是半分辨率）；转 RGB 用 canvas.go 里同一套定点表。黑地板（r<8,g<4,b<8 → 8,8,8）
// 防止暗部被 565 打包成 0 后被硬件色键抠成透明洞。
func ecDecode565(jpg []byte) []byte {
	img, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		return nil
	}
	src, ok := img.(*image.YCbCr)
	if !ok {
		return nil
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	initYCbCrTables()

	scale := float64(mapDstW) / float64(sw)
	if sy := float64(mapDstH) / float64(sh); sy > scale {
		scale = sy
	}
	xoff := (float64(sw) - float64(mapDstW)/scale) / 2

	// 采样表：源坐标（浮点，已减 0.5 对齐像素中心）
	x0i := make([]int, mapDstW)
	x1i := make([]int, mapDstW)
	xf := make([]float64, mapDstW)
	cx := make([]int, mapDstW)
	for x := 0; x < mapDstW; x++ {
		s := xoff + (float64(x)+0.5)/scale - 0.5
		if s < 0 {
			s = 0
		}
		if s > float64(sw-1) {
			s = float64(sw - 1)
		}
		i := int(s)
		if i > sw-2 {
			i = sw - 2
		}
		if i < 0 {
			i = 0
		}
		x0i[x], xf[x] = i, s-float64(i)
		x1i[x] = i + 1
		if x1i[x] > sw-1 {
			x1i[x] = sw - 1
		}
		v := xoff + (float64(x)+0.5)/scale
		ci := int(v)
		if ci >= sw {
			ci = sw - 1
		}
		cx[x] = ci
	}
	y0i := make([]int, mapDstH)
	y1i := make([]int, mapDstH)
	yf := make([]float64, mapDstH)
	cy := make([]int, mapDstH)
	for y := 0; y < mapDstH; y++ {
		s := (float64(y)+0.5)/scale - 0.5
		if s < 0 {
			s = 0
		}
		if s > float64(sh-1) {
			s = float64(sh - 1)
		}
		i := int(s)
		if i > sh-2 {
			i = sh - 2
		}
		if i < 0 {
			i = 0
		}
		y0i[y], yf[y] = i, s-float64(i)
		y1i[y] = i + 1
		if y1i[y] > sh-1 {
			y1i[y] = sh - 1
		}
		v := (float64(y) + 0.5) / scale
		ci := int(v)
		if ci >= sh {
			ci = sh - 1
		}
		cy[y] = ci
	}

	// CbCr 索引：按实际子采样取
	cidx := func(sx, sy int) (int, int) {
		switch src.SubsampleRatio {
		case image.YCbCrSubsampleRatio420:
			return (sy/2)*src.CStride + sx/2, 0
		case image.YCbCrSubsampleRatio422:
			return sy*src.CStride + sx/2, 0
		case image.YCbCrSubsampleRatio440:
			return (sy/2)*src.CStride + sx, 0
		default:
			return sy*src.CStride + sx, 0
		}
	}

	out := make([]byte, mapDstW*mapDstH*2)
	Y := src.Y
	YStride := src.YStride
	Cb := src.Cb
	Cr := src.Cr
	minY, minX := sb.Min.Y, sb.Min.X
	if src.SubsampleRatio == image.YCbCrSubsampleRatio420 {
		// ---- 4:2:0 快路径（仪表小地图帧都是 4:2:0）----
		// 原逐像素循环有：每像素调闭包 cidx 走 switch、Y 双线性 4 次 float64 转换、
		// 两个 1-x 乘加；660×660→685×720 约 49 万像素，在 i.MX6 单核上占几十毫秒。
		// 这里把权重预成 16.16 定点（int32），CbCr 行基与列索引提前算好，纯整数运算。
		wx := make([]int32, mapDstW)
		cx2 := make([]int, mapDstW)
		for x := 0; x < mapDstW; x++ {
			wx[x] = int32(xf[x]*65536 + 0.5)
			cx2[x] = cx[x] / 2
		}
		for y := 0; y < mapDstH; y++ {
			iy0, iy1 := y0i[y], y1i[y]
			wy := int32(yf[y]*65536 + 0.5)
			wy1 := 65536 - wy
			r0 := (minY+iy0)*YStride + minX
			r1 := (minY+iy1)*YStride + minX
			cRow := (cy[y] / 2) * src.CStride
			off := y * mapDstW * 2
			for x := 0; x < mapDstW; x++ {
				w := wx[x]
				w1 := 65536 - w
				xa, xb := x0i[x], x1i[x]
				top := int32(Y[r0+xa])*w1 + int32(Y[r0+xb])*w
				bot := int32(Y[r1+xa])*w1 + int32(Y[r1+xb])*w
				yi := int32((int64(top)*int64(wy1) + int64(bot)*int64(wy) + (1 << 31)) >> 32)
				if yi > 255 {
					yi = 255
				}
				ci := cRow + cx2[x]
				yy := ycbcrY[yi]
				cb := int32(Cb[ci])
				cr := int32(Cr[ci])
				r := (yy + ycbcrR[cr]) >> 8
				g := (yy + ycbcrG1[cb] + ycbcrG2[cr]) >> 8
				bl := (yy + ycbcrB[cb]) >> 8
				if r < 0 {
					r = 0
				} else if r > 255 {
					r = 255
				}
				if g < 0 {
					g = 0
				} else if g > 255 {
					g = 255
				}
				if bl < 0 {
					bl = 0
				} else if bl > 255 {
					bl = 255
				}
				if r < 8 && g < 4 && bl < 8 {
					r, g, bl = 8, 8, 8
				}
				v := pack565(uint8(r), uint8(g), uint8(bl))
				if v == 0 {
					v = 1
				}
				out[off] = byte(v)
				out[off+1] = byte(v >> 8)
				off += 2
			}
		}
		return out
	}
	for y := 0; y < mapDstH; y++ {
		iy0, iy1 := y0i[y], y1i[y]
		wy := yf[y]
		r0 := (minY+iy0)*YStride + minX
		r1 := (minY+iy1)*YStride + minX
		off := y * mapDstW * 2
		for x := 0; x < mapDstW; x++ {
			yx := x0i[x]
			xa, xb := x1i[x], xf[x]
			// Y 双线性
			top := float64(Y[r0+yx])*(1-xb) + float64(Y[r0+xa])*xb
			bot := float64(Y[r1+yx])*(1-xb) + float64(Y[r1+xa])*xb
			yi := int32(top*(1-wy) + bot*wy + 0.5)
			if yi > 255 {
				yi = 255
			}
			ci, _ := cidx(cx[x], cy[y])
			cb := int32(Cb[ci])
			cr := int32(Cr[ci])
			yy := ycbcrY[yi]
			r := (yy + ycbcrR[cr]) >> 8
			g := (yy + ycbcrG1[cb] + ycbcrG2[cr]) >> 8
			b := (yy + ycbcrB[cb]) >> 8
			if r < 0 {
				r = 0
			} else if r > 255 {
				r = 255
			}
			if g < 0 {
				g = 0
			} else if g > 255 {
				g = 255
			}
			if b < 0 {
				b = 0
			} else if b > 255 {
				b = 255
			}
			if r < 8 && g < 4 && b < 8 {
				r, g, b = 8, 8, 8
			}
			v := pack565(uint8(r), uint8(g), uint8(b))
			if v == 0 {
				v = 1 // 0 是 fb1 色键，纯黑会变透明洞
			}
			out[off] = byte(v)
			out[off+1] = byte(v >> 8)
			off += 2
		}
	}
	return out
}
