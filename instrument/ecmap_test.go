package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

// 构造一条 ECluster 记录并写进一个最小环形缓冲文件，验证能原样取回 JPEG。
func TestECGrabLatest(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 256, 256))
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), uint8(x ^ y), 255})
		}
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, img, nil); err != nil {
		t.Fatal(err)
	}
	payload := jb.Bytes()

	ring := make([]byte, 1<<20)
	off := 100
	binary.LittleEndian.PutUint32(ring[off:], uint32(len(payload)+12)) // u1
	binary.LittleEndian.PutUint32(ring[off+4:], 0xaaaa0003)            // u2
	binary.LittleEndian.PutUint32(ring[off+8:], ecRecTypeJpeg)         // u3
	binary.LittleEndian.PutUint32(ring[off+12:], uint32(len(payload))) // u4
	copy(ring[off+16:], payload)
	end := uint32(off + 16 + len(payload))

	dir := t.TempDir()
	p := filepath.Join(dir, "ECluster")
	buf := make([]byte, ecBase+len(ring))
	binary.LittleEndian.PutUint32(buf[ecRingOff:], uint32(len(ring)))
	binary.LittleEndian.PutUint32(buf[ecWOff:], end)
	copy(buf[ecBase:], ring)
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got := ecGrabLatest(f, int64(len(ring)), end)
	if !bytes.Equal(got, payload) {
		t.Fatalf("ecGrabLatest 取回的负载不对：got %d 字节 want %d", len(got), len(payload))
	}
}

// 回绕：记录尾部贴着环尾，回溯窗口跨过 0 点也要能找到（用跨环读取验证）。
func TestECRingReadWrap(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "ECluster")
	ring := 4096
	buf := make([]byte, ecBase+ring)
	for i := 0; i < ring; i++ {
		buf[ecBase+i] = byte(i)
	}
	if err := os.WriteFile(p, buf, 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := ecRingRead(f, int64(ring), int64(ring-3), 6)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{byte(ring - 3), byte(ring - 2), byte(ring - 1), 0, 1, 2}
	if !bytes.Equal(got, want) {
		t.Fatalf("跨环读取不对：got %v want %v", got, want)
	}
}

// 解码+缩放：输出尺寸正确、打包成 565 且不含色键 0。
func TestECDecode565(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 660, 660))
	for y := 0; y < 660; y++ {
		for x := 0; x < 660; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), uint8((x + y) % 256), 255})
		}
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	pix := ecDecode565(jb.Bytes(), 0x0A0C10)
	if want := mapDstW * mapDstH * 2; len(pix) != want {
		t.Fatalf("输出 %d 字节，应为 %d", len(pix), want)
	}
	zero := 0
	for i := 0; i+1 < len(pix); i += 2 {
		if pix[i] == 0 && pix[i+1] == 0 {
			zero++
		}
	}
	if zero > 0 {
		t.Fatalf("有 %d 个 565 像素为 0（会被硬件色键抠成透明）", zero)
	}
}
