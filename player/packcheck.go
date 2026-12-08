//go:build ignore

// packcheck 校验 P7LZ 帧包：解压指定帧并导出 PNG，肉眼确认画面没花。
// 用法：cd player && go run packcheck.go charge.pack out_prefix 0,80,160
package main

import (
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"strconv"
	"strings"

	"github.com/pierrec/lz4/v4"
)

func main() {
	d, err := os.ReadFile(os.Args[1])
	if err != nil {
		panic(err)
	}
	if string(d[0:4]) != "P7LZ" {
		panic("bad magic")
	}
	count := int(binary.LittleEndian.Uint32(d[8:12]))
	w := int(binary.LittleEndian.Uint32(d[12:16]))
	h := int(binary.LittleEndian.Uint32(d[16:20]))
	fps := int(binary.LittleEndian.Uint32(d[20:24]))
	fmt.Printf("count=%d %dx%d fps=%d size=%.1fMB\n", count, w, h, fps, float64(len(d))/1048576.0)

	want := []int{0, count / 2, count - 1}
	if len(os.Args) > 3 {
		want = nil
		for _, s := range strings.Split(os.Args[3], ",") {
			v, _ := strconv.Atoi(strings.TrimSpace(s))
			want = append(want, v)
		}
	}
	pos := 24
	raw := make([]byte, w*h*2)
	for i := 0; i < count; i++ {
		cl := int(binary.LittleEndian.Uint32(d[pos : pos+4]))
		pos += 4
		block := d[pos : pos+cl]
		pos += cl
		keep := false
		for _, k := range want {
			if k == i {
				keep = true
			}
		}
		if !keep {
			continue
		}
		n, err := lz4.UncompressBlock(block, raw)
		if err != nil || n != len(raw) {
			fmt.Printf("frame %d 解压失败 n=%d err=%v\n", i, n, err)
			continue
		}
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p := y*w*2 + x*2
				v := uint16(raw[p]) | uint16(raw[p+1])<<8
				r := uint8((v >> 11) & 0x1F)
				g := uint8((v >> 5) & 0x3F)
				b := uint8(v & 0x1F)
				img.Set(x, y, color.RGBA{r << 3, g << 2, b << 3, 255})
			}
		}
		out := fmt.Sprintf("%s_%03d.png", os.Args[2], i)
		f, _ := os.Create(out)
		png.Encode(f, img)
		f.Close()
		fmt.Println("wrote", out)
	}
}
