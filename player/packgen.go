//go:build ignore

// packgen 把 ffmpeg 导出的 rawvideo(rgb24) 打成 P7LZ 帧包。
//
// 用法：
//   cd player && go run packgen.go in.rgb out.pack [w h fps]
//
// 帧包格式（全部小端，与 player/pack.go 的解析一致）：
//   "P7LZ" | ver=1 | count | w | h | fps | (clen + LZ4 block) × count
// 每帧解压后固定 w*h*2 字节 RGB565（小端），播放器再 2 倍复制到 1920×720。
package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strconv"

	"github.com/pierrec/lz4/v4"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintln(os.Stderr, "usage: packgen <in.rgb> <out.pack> [w h fps]")
		os.Exit(2)
	}
	w, h, fps := 960, 360, 24
	if len(os.Args) >= 6 {
		w, _ = strconv.Atoi(os.Args[3])
		h, _ = strconv.Atoi(os.Args[4])
		fps, _ = strconv.Atoi(os.Args[5])
	}
	src, err := os.ReadFile(os.Args[1])
	if err != nil {
		fail(err)
	}
	frameIn := w * h * 3
	count := len(src) / frameIn
	if count == 0 {
		fail(fmt.Errorf("输入不足一帧：%d 字节，单帧需 %d", len(src), frameIn))
	}
	raw := make([]byte, w*h*2)
	dst := make([]byte, lz4.CompressBlockBound(len(raw)))

	out, err := os.Create(os.Args[2])
	if err != nil {
		fail(err)
	}
	defer out.Close()

	head := make([]byte, 24)
	copy(head[0:4], "P7LZ")
	binary.LittleEndian.PutUint32(head[4:], 1)
	binary.LittleEndian.PutUint32(head[8:], uint32(count))
	binary.LittleEndian.PutUint32(head[12:], uint32(w))
	binary.LittleEndian.PutUint32(head[16:], uint32(h))
	binary.LittleEndian.PutUint32(head[20:], uint32(fps))
	if _, err := out.Write(head); err != nil {
		fail(err)
	}

	lenBuf := make([]byte, 4)
	total := 0
	rawFrame := 0
	floored := 0
	for i := 0; i < count; i++ {
		seg := src[i*frameIn : (i+1)*frameIn]
		// RGB888 → RGB565 小端，同时做 floorKey。
		//
		// 播放器给前景层设的色键是 Key=0（纯黑=透明），原厂画面会从纯黑像素透出来。
		// 视频里的车轮、车底阴影、夜空很容易量化成 RGB565 恰好为 0，不处理就会
		// 一块块漏出原厂仪表（2026-12-09 车主发现"车轮穿透显示原厂画面"）。
		// 抬到 (r=1,g=2,b=1)=0x0841，对应 R/G/B≈8/8/8，肉眼与纯黑无差别。
		for p := 0; p < w*h; p++ {
			r := uint16(seg[p*3]) >> 3
			g := uint16(seg[p*3+1]) >> 2
			b := uint16(seg[p*3+2]) >> 3
			if r == 0 && g == 0 && b == 0 {
				r, g, b = 1, 2, 1
				floored++
			}
			v := r<<11 | g<<5 | b
			raw[p*2] = byte(v)
			raw[p*2+1] = byte(v >> 8)
		}
		n, err := lz4.CompressBlock(raw, dst, nil)
		if err != nil {
			fail(fmt.Errorf("frame %d 压缩失败: %v", i, err))
		}
		payload := dst[:n]
		if n == 0 {
			// 播放器用 UncompressBlock，n==0 会被判成失败——退回原始数据也会失败，
			// 所以这里直接报错，宁可换帧率/尺寸重打，也不要塞一个播不了的包。
			fail(fmt.Errorf("frame %d 不可压缩（LZ4 返回 0）", i))
		}
		binary.LittleEndian.PutUint32(lenBuf, uint32(n))
		if _, err := out.Write(lenBuf); err != nil {
			fail(err)
		}
		if _, err := out.Write(payload); err != nil {
			fail(err)
		}
		total += n
		rawFrame++
	}
	fmt.Printf("OK %d 帧 %dx%d @%d → %s（压缩后 %.1f MB，平均 %.0f KB/帧）\n",
		rawFrame, w, h, fps, os.Args[2], float64(total)/1048576.0, float64(total)/float64(rawFrame)/1024.0)
	fmt.Printf("floorKey 抬升像素 %d 个（%.3f%%，这些原本会被色键抠成透明）\n",
		floored, 100.0*float64(floored)/float64(rawFrame*w*h))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "packgen:", err)
	os.Exit(1)
}
