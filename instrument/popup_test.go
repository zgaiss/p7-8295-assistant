package main

import (
	"testing"
	"time"
)

func TestPopupWindows(t *testing.T) {
	p := newPopupDetector()
	now := time.Unix(1700000000, 0)

	if g := p.gate(now); g.L || g.R {
		t.Fatalf("默认不应有弹窗: %+v", g)
	}
	p.observeProperty("host-icm-wheel-key", int32(1000), now)
	if g := p.gate(now.Add(time.Second)); !g.L || g.R {
		t.Fatalf("左键 1s 后应只隐藏左侧: %+v", g)
	}
	if g := p.gate(now.Add(3 * time.Second)); g.L || g.R {
		t.Fatalf("左键窗口应过期: %+v", g)
	}

	now2 := now.Add(4 * time.Second)
	p.observeProperty("host-icm-osdshow", int32(0), now2)
	if g := p.gate(now2.Add(100 * time.Millisecond)); !g.R || g.L {
		t.Fatalf("OSD 应只隐藏右侧: %+v", g)
	}
}

func TestPopupDoorAndGear(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p := newPopupDetector()
	p.observeProperty("host_bcm_door", []int32{0, 1, 0, 0}, now)
	p.observeProperty("host_vcu_current_gearlev", int32(4), now) // P
	if g := p.gate(now); g.L || g.R {
		t.Fatalf("P 档开门不应隐藏: %+v", g)
	}
	p.observeProperty("host_vcu_current_gearlev", int32(1), now) // D
	if g := p.gate(now); !g.L {
		t.Fatalf("D 档开门应隐藏左侧: %+v", g)
	}
	// 开门是 R 档清窗的例外：R+开门仍按左侧让位（参考 v0.3.99）。
	p.observeProperty("host_vcu_current_gearlev", int32(3), now) // R
	if g := p.gate(now); !g.L {
		t.Fatalf("R 档开门应隐藏左侧: %+v", g)
	}
	// 关门后纯倒车不隐藏。
	p.observeProperty("host_bcm_door", []int32{0, 0, 0, 0}, now)
	if g := p.gate(now); g.L || g.R {
		t.Fatalf("R 档关门不应隐藏: %+v", g)
	}
	// N 档确认（nrem）是 R 档清窗的另一个例外。
	p.observeProperty("host_egear_n_remind", int32(1), now)
	if g := p.gate(now); !g.L {
		t.Fatalf("N 档确认应隐藏左侧: %+v", g)
	}
}

func TestPopupRadarAndTips(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p := newPopupDetector()
	p.observeProperty("host_vcu_current_gearlev", int32(1), now)
	p.observeProperty("host_eradar_display_state", int32(2), now)
	if g := p.gate(now); !g.L {
		t.Fatalf("雷达视图应隐藏左侧: %+v", g)
	}
	p.observeProperty("host_eradar_display_state", int32(0), now)
	if g := p.gate(now); g.L {
		t.Fatalf("雷达视图关闭后应恢复: %+v", g)
	}
	p.observeProperty("host_mcu_eautopilot_tips_id", int32(188), now)
	if g := p.gate(now); !g.L || g.Why != "tips" {
		t.Fatalf("tips=188 应隐藏左侧: %+v", g)
	}
	if g := p.gate(now.Add(7 * time.Second)); g.L {
		t.Fatalf("tips 防御窗口过后应恢复: %+v", g)
	}
	p.observeProperty("host_mcu_eautopilot_tips_id", int32(255), now)
	if g := p.gate(now); g.L {
		t.Fatalf("tips=255 应恢复: %+v", g)
	}
}

func TestPopupCclEdgeAndCall(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p := newPopupDetector()
	p.observeProperty("host_mcu_eacc_cc_light", int32(6), now)
	if g := p.gate(now); g.L {
		t.Fatalf("6=待命不应触发: %+v", g)
	}
	p.observeProperty("host_mcu_eacc_cc_light", int32(4), now)
	if g := p.gate(now.Add(time.Second)); !g.L || g.Why != "ccl" {
		t.Fatalf("6→4 边沿应隐藏左侧: %+v", g)
	}
	if g := p.gate(now.Add(4 * time.Second)); g.L {
		t.Fatalf("ACC 窗口应过期: %+v", g)
	}

	now2 := now.Add(5 * time.Second)
	p.observeProperty("host_icm_bluetooth_phone", `{"status":1,"number":"x"}`, now2)
	if g := p.gate(now2); !g.R || g.Why != "call" {
		t.Fatalf("来电响铃应隐藏右侧: %+v", g)
	}
	p.observeProperty("host_icm_bluetooth_phone", `{"status":3}`, now2)
	if g := p.gate(now2); g.R {
		t.Fatalf("通话中不隐藏: %+v", g)
	}
}

func TestPopupMenuAndCardKeys(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p := newPopupDetector()
	p.observeProperty("host_icm_wheel_key", `{"wheelKey":1081}`, now)
	if g := p.gate(now); !g.L || g.Why != "cardL" {
		t.Fatalf("切左卡应隐藏左侧: %+v", g)
	}
	if g := p.gate(now.Add(2 * time.Second)); g.L {
		t.Fatalf("切卡窗口应过期: %+v", g)
	}
	now2 := now.Add(3 * time.Second)
	p.observeProperty("host_icm_wheel_key", int32(1084), now2)
	if g := p.gate(now2); !g.R || g.Why != "cardR" {
		t.Fatalf("切右卡应隐藏右侧: %+v", g)
	}
	p.observeProperty("host_icm_sync_signal",
		`{"LeftSwitchMode":1,"RightSwitchMode":0,"SyncProgress":1}`, now2)
	if g := p.gate(now2); !g.L {
		t.Fatalf("左卡菜单应隐藏左侧: %+v", g)
	}
	p.observeProperty("host_icm_sync_signal",
		`{"LeftSwitchMode":1,"RightSwitchMode":0,"SyncProgress":0}`, now2)
	if g := p.gate(now2); g.L {
		t.Fatalf("菜单关闭应恢复: %+v", g)
	}
}

func TestPopupStaleFailOpen(t *testing.T) {
	now := time.Unix(1700000000, 0)
	p := newPopupDetector()
	p.observeProperty("host_bcm_door", int32(1), now)
	p.observeProperty("host_vcu_current_gearlev", int32(1), now)
	p.pollOK(now)
	if g := p.gate(now); !g.L {
		t.Fatalf("应隐藏左侧: %+v", g)
	}
	// 总线 5s 没有任何成功读数：锁存项清掉，不能永久隐藏。
	if g := p.gate(now.Add(6 * time.Second)); g.L || g.R {
		t.Fatalf("总线失效应 fail-open: %+v", g)
	}
}

func TestPopupPropertyNameVariants(t *testing.T) {
	now := time.Unix(1700000000, 0)
	for _, name := range []string{
		"host-icm-osdshow", "host_icm_osdshow", "host_icm_osd_show",
	} {
		p := newPopupDetector()
		p.observeProperty(name, int32(1), now)
		if g := p.gate(now); !g.R {
			t.Fatalf("%s 未识别: %+v", name, g)
		}
	}
	for _, name := range []string{"host-vcu-current-gearlev", "host_vcu_current_gearlev"} {
		p := newPopupDetector()
		p.observeProperty(name, int32(4), now)
		p.observeProperty("host_bcm_door", int32(1), now)
		if g := p.gate(now); g.L {
			t.Fatalf("%s P 档开门不应隐藏: %+v", name, g)
		}
	}
}

func TestPopupStatusDiagnostics(t *testing.T) {
	s := snapshot{pop: popupGate{L: true, Why: "key", MsL: 1234}}
	doc := buildStatus(s, defaultConfig(), true, false, "")
	if doc.PopupL != 1 || doc.PopupR != 0 || doc.PopupMsL != 1234 || doc.PopupWhy != "key" {
		t.Fatalf("status 诊断字段错: %+v", doc)
	}
	if !doc.LyricScroll || doc.NavLeft {
		t.Fatalf("默认开关错: %+v", doc)
	}
}

func TestPopupDBusStructValues(t *testing.T) {
	now := time.Unix(1700000000, 0)
	ts := int64(14907873300113)
	structStr := func(s string) []any { return []any{int32(0), int32(0), s, ts} }

	// host_icm_wheel_key 在 PropertiesChanged 里是 (iisx) 结构，不是裸字符串。
	p := newPopupDetector()
	p.observeProperty("host_icm_wheel_key", structStr(`{"wheelKey":1002}`), now)
	if g := p.gate(now); !g.L {
		t.Fatalf("结构体 wheelKey 未触发左侧: %+v", g)
	}

	// 手机来电 (iisx)
	p = newPopupDetector()
	p.observeProperty("host_icm_bluetooth_phone", structStr(`{"status":1}`), now)
	if g := p.gate(now); !g.R || g.Why != "call" {
		t.Fatalf("结构体 phone 未触发右侧: %+v", g)
	}

	// 切卡菜单 (iisx)
	p = newPopupDetector()
	p.observeProperty("host_icm_sync_signal", structStr(`{"LeftSwitchMode":1,"SyncProgress":1}`), now)
	if g := p.gate(now); !g.L {
		t.Fatalf("结构体 sync 未触发左侧: %+v", g)
	}

	// 车门 (iiaix)
	p = newPopupDetector()
	p.observeProperty("host_bcm_door", []any{int32(0), int32(0), []int32{0, 1, 0, 0}, ts}, now)
	p.observeProperty("host_vcu_current_gearlev", []any{int32(0), int32(0), int32(1), ts}, now)
	if g := p.gate(now); !g.L {
		t.Fatalf("结构体车门未触发左侧: %+v", g)
	}

	// ACC tips (iiix)
	p = newPopupDetector()
	p.observeProperty("host_mcu_eautopilot_tips_id", []any{int32(0), int32(0), int32(188), ts}, now)
	if g := p.gate(now); !g.L || g.Why != "tips" {
		t.Fatalf("结构体 tips 未触发左侧: %+v", g)
	}
}

// 静音键比 OSD 早约 30ms：单独到达时也先按右侧 OSD 预避让。
func TestMuteButtonPreHidesRight(t *testing.T) {
	p := newPopupDetector()
	now := time.Now()
	p.observeProperty("host_sws_rmute_button", int32(1), now)
	if g := p.gate(now); !g.R || g.L {
		t.Fatalf("静音键应先隐藏右侧: %+v", g)
	}
}
