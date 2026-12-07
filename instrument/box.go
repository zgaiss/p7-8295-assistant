package main

// box：采集线程与渲染线程之间的共享状态。
//
// 定义放在无平台约束的文件里（而不是 daemon.go），这样主机就能直接构造 box
// 断言 ext 折算与 TTL 语义（见 ext_test.go）；daemon.go 只保留 Linux 独占的主循环。

import (
	"sync"
	"time"
)

// box 是采集线程与渲染线程之间的共享状态
type box struct {
	mu      sync.Mutex
	s       snapshot
	extAt   time.Time
	cfgAt   time.Time
	cfg     Config
	ext     ExtData
	night   bool
	logLine string

	// 数据偶发读不到时的计数（轮转页/瞬时空值），用于"保持上一次值"而不是让界面闪没
	tripFail  int
	cabinFail int

	// 车机推来的高精度四轮胎压（bar，FL FR RL RR）与收到时刻。
	// 总线上只有 0.1 bar 分辨率，这里优先用车机 CarProperty 的 kPa 值。
	tpExt   [4]float64
	tpExtAt time.Time

	// 原厂画面亮度采样（判昼夜）：仪表优先，采样不可靠才回落车机/时间
	lumAt    time.Time
	lumNight bool
	lumValid bool
	lumCount int

	// 原厂弹窗避让：ECluster D-Bus 事件/轮询状态机（见 popup.go）
	pop *popupDetector

	// 充电让出：仪表 DBus 的原始读数 + 去抖后的判定结果（状态机在 charge.go）
	chgS chargeState

	// 控制视频模式进出的充电判定：非对称去抖（进快出慢），跨轮持久。
	// chg.on 偶发读到 false 不应立刻退出视频模式——那会触发近 6 秒阻塞 + 黑闪。
	chgOnDeb chgOnDebounce

	// 连续多少轮「电流和 MCU 状态同时读不到」。短时间读不到时保持上次结论
	// （防 DBus 偶发超时打断视频），但超过上限必须保守判定为未充电——
	// 否则一次误判会让 chg.on 永久卡在 true，视频模式再也退不出来。
	chgBlind int

	// chargeOnNow 的上一拍结论：盲读（两条关键输入都读不到）时沿用它。
	// 只由充电采集 goroutine 读写，不再回读 b.s.chg.on，避免和渲染循环抢锁。
	chgOnLast bool

	// 上一次「整页采集」的 on 结论：会话峰值/时长的清零靠它判断新会话。
	// 不能用 b.s.chg.on——轻探针每拍都会更新它，用它判断新会话永远不成立。
	chgPrevOn bool

	// 本次充电会话的起点：sessSec 按真实经过时间算，不按采样轮次算。
	chgSessStart time.Time
}
