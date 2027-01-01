//go:build !linux

package main

// 非 Linux（主机单测）没有 p7maphw 硬解链路：全部退化为不可用，ecmap 走软件解码。

import "log"

func hwmapStart(dir string, lg *log.Logger) {}
func hwmapStop()                            {}
func hwmapReady() bool                      { return false }
func hwmapStatus() uint32                   { return 2 }
func hwmapErrCode() uint32                  { return 0 }
func hwmapProdBeat() uint32                 { return 0 }
func hwmapSetActive(v bool)                 {}
func hwmapBeat()                            {}
func hwmapPoll() ([]byte, uint32, bool)     { return nil, 0, false }
