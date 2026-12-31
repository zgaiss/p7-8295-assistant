//go:build !linux

package main

// bgFastScan 非 linux（主机单测）无 fb0 mmap：返回 fast=false，调用方回落 cv.bg.at。
func bgFastScan(bg bgPix, z mapUiZone, W int, px []byte) (minx, miny, maxx, maxy int, wrote, fast bool) {
	return 0, 0, 0, 0, false, false
}

// mapFeatherProbe 非 linux 无 fb0：空实现（底色保持 0=黑）。
func mapFeatherProbe(bg bgPix) {}
