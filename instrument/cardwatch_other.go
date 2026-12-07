//go:build !linux

package main

// 主机测试/其它平台：没有 inotify，保留轮询与 D-Bus 事件唤醒。
func watchCardProps(wake func()) func() { return func() {} }
