package main

// 电池容量自校准结果的持久化。
//
// 自校准靠「行程能耗 ÷ SOC 下降」反推真实可用容量，跑够一段路（SOC 降 5%、
// 里程 15km）才出一个样本，多次低通后才收敛。如果只放内存，每次 daemon
// 重启都要从零重跑几十公里，用户看到的就是"老是未校准"。
// 所以把收敛值落盘（dyncap.txt，一行浮点），启动时读回来继续用。

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func dynCapPath() string { return filepath.Join(appDir(), "dyncap.txt") }

// loadDynCap 读上次的实测容量。范围外的值视为脏数据丢弃。
func loadDynCap() (float64, bool) {
	d, err := os.ReadFile(dynCapPath())
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(d)), 64)
	if err != nil || v < 20 || v > 150 {
		return 0, false
	}
	return v, true
}

// saveDynCap 落盘。只在自校准出样本时调用（间隔至少十几公里），写入频率很低。
func saveDynCap(v float64) {
	_ = os.WriteFile(dynCapPath(), []byte(strconv.FormatFloat(v, 'f', 2, 64)), 0644)
}
