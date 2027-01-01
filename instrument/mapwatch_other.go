//go:build !linux

package main

// mapOEMWatch 非 linux（主机单测）没有 fb0：永远报告"未变化"。
type mapOEMWatch struct{}

func (w *mapOEMWatch) changed(bg bgPix) bool { return false }
