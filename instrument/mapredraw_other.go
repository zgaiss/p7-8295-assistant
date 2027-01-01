//go:build !linux

package main

import "log"

// bgFastScan 非 linux（主机单测）无 fb0 mmap：返回 fast=false，调用方回落 cv.bg.at。
func bgFastScan(bg bgPix, z mapUiZone, W int, px []byte, thr int, dark bool) (minx, miny, maxx, maxy int, wrote, fast bool) {
	return 0, 0, 0, 0, false, false
}

// openMapBg 非 linux（主机单测）无 fb0：羽化退化为不混色。
func openMapBg() mapBgReader { return nil }

// startMapUiScanner 非 linux 无 fb0 内存直读：不启后台扫描，paintMapUi 走原逐像素回落。
func startMapUiScanner(lg *log.Logger) {}
