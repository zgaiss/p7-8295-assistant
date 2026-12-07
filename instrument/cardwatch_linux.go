//go:build linux

package main

// 原厂持久属性文件的事件源。
//
// persist.hmi.left_card / right_card 由属性服务落成 /data/property/ 下的文件；
// 监听目录里的写入/rename 事件，比 2s 轮询更接近实时。
//
// 只做事件通知，不直接据文件内容做判断：值仍由 getprop 读取，
// 这样属性服务缓存与文件不一致时也不会误判。

import (
	"bytes"
	"sync"
	"syscall"
	"unsafe"
)

const cardPropDir = "/data/property"

// watchCardProps 监听属性目录；命中左右卡文件时调用 wake。
// 返回停止函数：关闭 fd 让阻塞的 Read 返回，goroutine 自行退出。
func watchCardProps(wake func()) func() {
	fd, err := syscall.InotifyInit()
	if err != nil {
		return func() {}
	}
	syscall.CloseOnExec(fd)

	// 目录监听负责 create/rename；两个文件的直接监听负责原地写（IN_MODIFY）。
	// 文件被原子替换后直接监听会失效，所以目录监听必须保留。
	mask := uint32(syscall.IN_MODIFY | syscall.IN_CLOSE_WRITE | syscall.IN_ATTRIB |
		syscall.IN_MOVED_TO | syscall.IN_CREATE)
	_, err = syscall.InotifyAddWatch(fd, cardPropDir, mask)
	if err != nil {
		syscall.Close(fd)
		return func() {}
	}
	wdL, _ := syscall.InotifyAddWatch(fd, cardPropDir+"/"+cardPropLeft, mask)
	wdR, _ := syscall.InotifyAddWatch(fd, cardPropDir+"/"+cardPropRight, mask)

	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := syscall.Read(fd, buf)
			if err != nil {
				return
			}
			for off := 0; off+syscall.SizeofInotifyEvent <= n; {
				ev := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[off]))
				nameLen := int(ev.Len)
				hit := false
				if nameLen > 0 && off+syscall.SizeofInotifyEvent+nameLen <= n {
					raw := buf[off+syscall.SizeofInotifyEvent : off+syscall.SizeofInotifyEvent+nameLen]
					if i := bytes.IndexByte(raw, 0); i >= 0 {
						raw = raw[:i]
					}
					name := string(raw)
					hit = name == cardPropLeft || name == cardPropRight
				} else if int(ev.Wd) == wdL || int(ev.Wd) == wdR {
					hit = true
				}
				if hit {
					wake()
				}
				off += syscall.SizeofInotifyEvent + nameLen
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() { syscall.Close(fd) })
	}
}
