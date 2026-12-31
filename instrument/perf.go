package main

// 仪表硬件性能采集：CPU / 内存 / 温度 / 进程 RSS，供调试窗口实时显示。
//
// 全部读本地 /proc 与 /sys，不涉及车机往返。
// CPU 需要两次采样算差值，所以独立 goroutine 每 1.5 秒跑一次；
// 只有性能调试开关（features.perfDebug）打开时才真正采样，关闭时该 goroutine
// 什么都不读（只每 1.5 秒检查一次开关），不占 /proc /sys 开销。
// 帧率与绘制各段耗时由主循环直接写入（它本来就在统计）。

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type perfStat struct {
	FPS       float64
	LoopMaxMs int64
	DrawMs    int64
	PaintMs   int64
	BlitMs    int64
	CPU       float64 // 0..100
	MemUsedMB float64
	MemTotal  float64
	TempC     float64
	RSSMB     float64
	GPULoad   float64 // -1=不可用
	GPUMHz    float64 // -1=不可用
	MemAvail  bool    // MemAvailable 字段是否存在（诊断）
	At        time.Time
}

var (
	perfMu  sync.Mutex
	perfNow perfStat
	perfCPU [2]float64 // 上一次 total/idle
)

// perfSetFrame 主循环每 3 秒的统计结果写进来。
func perfSetFrame(fps float64, loopMax, draw, paint, blit int64) {
	perfMu.Lock()
	perfNow.FPS = fps
	perfNow.LoopMaxMs = loopMax
	perfNow.DrawMs = draw
	perfNow.PaintMs = paint
	perfNow.BlitMs = blit
	perfMu.Unlock()
}

// perfSnapshot 取一份当前值（拷贝，调用方无需持锁）。
func perfSnapshot() perfStat {
	perfMu.Lock()
	defer perfMu.Unlock()
	return perfNow
}

// perfSampleInterval 性能采集周期：1.5 秒一次。
// CPU 占用靠两次 /proc/stat 差值算：周期太短差值噪声大，太长窗口读数滞后。
const perfSampleInterval = 1500 * time.Millisecond

// perfLoop 后台采集 CPU/内存/温度。stop 关掉即返回。
// 仅在 features.perfDebug 打开时采样；关闭时每 perfSampleInterval 只检查一次开关，
// 不读 /proc /sys、不更新 perfNow（清掉旧读数与 CPU 基线，重新打开时从新鲜差值算起）。
func perfLoop(b *box, stop <-chan struct{}) {
	for {
		if !perfEnabled(b) {
			perfReset()
			select {
			case <-stop:
				return
			case <-time.After(perfSampleInterval):
				continue
			}
		}
		st := perfReadAll()
		perfMu.Lock()
		if st.CPU >= 0 {
			perfNow.CPU = st.CPU
		}
		if st.MemTotal > 0 {
			perfNow.MemUsedMB, perfNow.MemTotal, perfNow.MemAvail = st.MemUsedMB, st.MemTotal, st.MemAvail
		}
		if st.TempC > 0 {
			perfNow.TempC = st.TempC
		}
		if st.RSSMB > 0 {
			perfNow.RSSMB = st.RSSMB
		}
		perfNow.GPULoad, perfNow.GPUMHz = st.GPULoad, st.GPUMHz
		perfNow.At = time.Now()
		perfMu.Unlock()
		select {
		case <-stop:
			return
		case <-time.After(perfSampleInterval):
		}
	}
}

// perfEnabled 性能调试开关是否打开（b.cfg 由 daemon 主循环在热加载时更新，这里锁内读）。
// b 为 nil（单测等）时按打开处理。
func perfEnabled(b *box) bool {
	if b == nil {
		return true
	}
	b.mu.Lock()
	on := b.cfg.Features.PerfDebug
	b.mu.Unlock()
	return on
}

// perfReset 清空性能读数与 CPU 差值基线（开关关闭时调用）。
// 这样关闭后不再持有任何采集状态，重新打开时首拍 CPU 重新建基线（返回 -1 保持上次值），
// 不会拿很久以前的 /proc/stat 差值算出一个假的占用率。
func perfReset() {
	perfMu.Lock()
	perfNow = perfStat{GPULoad: -1, GPUMHz: -1}
	perfCPU = [2]float64{}
	perfMu.Unlock()
}

// perfRead 一次完整采样。任一失败返回 0/-1，调用方按"无值"处理。
func perfRead() (cpu, memUsed, memTotal, temp, rss float64) {
	cpu = perfCPUOnce()
	memUsed, memTotal, _ = perfMem()
	temp = perfTemp()
	rss = perfRSS()
	return
}

// perfReadAll 采集全部指标（含 GPU / 内存字段诊断）。
func perfReadAll() perfStat {
	var st perfStat
	st.CPU = perfCPUOnce()
	var haveAvail bool
	st.MemUsedMB, st.MemTotal, haveAvail = perfMem()
	st.MemAvail = haveAvail
	st.TempC = perfTemp()
	st.RSSMB = perfRSS()
	// GPU：本车 Vivante 没暴露可读的负载节点（实测多个常见路径都不存在），
	// 用户 2026-12-09 定：读不到就不显示，不再每次采样去试这些路径。
	return st
}

// perfCPUOnce 读 /proc/stat 首行，用与上次的差值算占用率。
func perfCPUOnce() float64 {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return -1
	}
	line := strings.SplitN(string(b), "\n", 2)[0]
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return -1
	}
	var total, idle float64
	for i, s := range f[1:] {
		v, e := strconv.ParseFloat(s, 64)
		if e != nil {
			continue
		}
		total += v
		if i == 3 || i == 4 { // idle + iowait
			idle += v
		}
	}
	prevTotal, prevIdle := perfCPU[0], perfCPU[1]
	perfCPU[0], perfCPU[1] = total, idle
	if prevTotal <= 0 || total <= prevTotal {
		return -1 // 第一次没有基线
	}
	dt := total - prevTotal
	di := idle - prevIdle
	if dt <= 0 {
		return -1
	}
	p := (1 - di/dt) * 100
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return p
}

// perfMem 从 /proc/meminfo 取总量与可用量（换算 MB）。
//
// 注意：i.MX6 的内核较老，可能没有 MemAvailable 字段（只有 MemFree/Buffers/Cached）。
// 原来只认 MemAvailable，缺失时 avail=0 → 显示"已用=总量"（一直 750/750 的原因）。
// 这里做双路兼容：有 MemAvailable 就用，没有就用 Free+Buffers+Cached 估算。
func perfMem() (used, total float64, availField bool) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, false
	}
	var totKB, availKB, freeKB, bufKB, cacheKB float64
	var haveAvail bool
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		v, e := strconv.ParseFloat(f[1], 64)
		if e != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			totKB = v
		case "MemAvailable:":
			availKB, haveAvail = v, true
		case "MemFree:":
			freeKB = v
		case "Buffers:":
			bufKB = v
		case "Cached:":
			cacheKB = v
		}
	}
	if totKB <= 0 {
		return 0, 0, haveAvail
	}
	if !haveAvail {
		availKB = freeKB + bufKB + cacheKB
	}
	if availKB > totKB {
		availKB = totKB
	}
	return (totKB - availKB) / 1024, totKB / 1024, haveAvail
}

// perfGPU 读 GPU 负载与频率。i.MX6 是 Vivante，路径随内核/驱动版本差异大，
// 这里按常见位置逐个试；一个都没有就返回 -1（窗口显示"不可用"）。
func perfGPU() (load float64, freqMHz float64) {
	load, freqMHz = -1, -1
	// 负载：debugfs 最常见，其次sysfs
	for _, p := range []string{
		"/sys/kernel/debug/gc/load",
		"/sys/kernel/debug/gc/gpu_load",
		"/sys/class/galcore/gc_load",
		"/sys/devices/platform/galcore/gc_load",
	} {
		if v, ok := perfReadNum(p); ok {
			// 有的平台给 0-100，有的给 0-1000（千分比）
			if v > 100 && v <= 1000 {
				v /= 10
			}
			if v >= 0 && v <= 100 {
				load = v
				break
			}
		}
	}
	// 频率：devfreq 里名字含 gpu/gal/viv 的
	if ents, err := os.ReadDir("/sys/class/devfreq"); err == nil {
		for _, e := range ents {
			n := strings.ToLower(e.Name())
			if !strings.Contains(n, "gpu") && !strings.Contains(n, "gal") && !strings.Contains(n, "viv") {
				continue
			}
			if v, ok := perfReadNum("/sys/class/devfreq/" + e.Name() + "/cur_freq"); ok && v > 0 {
				freqMHz = v / 1e6
				break
			}
		}
	}
	return
}

// perfReadNum 读一个只含数字的 sysfs 文件。
func perfReadNum(path string) (float64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return 0, false
	}
	// 有些文件是多行/带单位，取第一段数字
	if i := strings.IndexAny(s, " \n"); i > 0 {
		s = s[:i]
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// perfTemp 取所有 thermal zone 的最高温度（℃）。
func perfTemp() float64 {
	paths, _ := os.ReadDir("/sys/class/thermal")
	best := 0.0
	for _, e := range paths {
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		b, err := os.ReadFile("/sys/class/thermal/" + e.Name() + "/temp")
		if err != nil {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
		if err != nil {
			continue
		}
		// 多数平台是毫摄氏度，少数直接给摄氏度
		if v > 1000 {
			v /= 1000
		}
		if v > best && v < 150 {
			best = v
		}
	}
	return best
}

// perfRSS 本进程常驻内存（MB）。
func perfRSS() float64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			f := strings.Fields(line)
			if len(f) >= 2 {
				if v, e := strconv.ParseFloat(f[1], 64); e == nil {
					return v / 1024
				}
			}
		}
	}
	return 0
}
