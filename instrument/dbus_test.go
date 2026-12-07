package main

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

// propsChanged 造一条 ECluster 的 PropertiesChanged。
func propsChanged(props map[string]any) *dbus.Signal {
	m := make(map[string]dbus.Variant, len(props))
	for k, v := range props {
		m[k] = dbus.MakeVariant(v)
	}
	return &dbus.Signal{
		Name: "org.freedesktop.DBus.Properties.PropertiesChanged",
		Body: []interface{}{busIface, m, []string{}},
	}
}

// propStruct 模拟 ECluster 的 (iiix)/(iiadx) 属性值：业务值在下标 2。
func propStruct(v any) []interface{} {
	return []interface{}{int32(0), int32(0), v, int64(1796678607932)}
}

// 属性名是下划线风格，值是 struct——两者都按实车报文来。
func TestApplySignalStructValues(t *testing.T) {
	var s snapshot
	sig := propsChanged(map[string]any{
		"host_vcu_current_gearlev": propStruct(int32(3)),
		"host_vcu_raw_car_speed":   propStruct(float64(42.5)),
	})
	if !applySignal(&s, sig, false) {
		t.Fatal("applySignal 没有报告变化")
	}
	if !s.gearOK || s.gear != 3 {
		t.Fatalf("gear = %v ok=%v，想要 3/true", s.gear, s.gearOK)
	}
	if !s.speedOK || s.speed != 42.5 {
		t.Fatalf("speed = %v ok=%v，想要 42.5/true", s.speed, s.speedOK)
	}
}

// 盲区只在 bsdSrc="bus" 时采信，默认 car 模式必须放手。
func TestApplySignalBsdGate(t *testing.T) {
	var s snapshot
	sig := propsChanged(map[string]any{
		"host_eind_lbsd": propStruct(int32(1)),
		"host_eind_rbsd": propStruct(int32(1)),
	})
	applySignal(&s, sig, false)
	if s.bsdL || s.bsdR {
		t.Fatal("bsdSrc=car 时不应采信总线盲区指示灯")
	}
	applySignal(&s, sig, true)
	if !s.bsdL || !s.bsdR {
		t.Fatal("bsdSrc=bus 时应更新盲区")
	}
}

// 旧代码用的短横线名字在实车报文里不存在，留一条回归断言防止改回去。
func TestApplySignalIgnoresDashNames(t *testing.T) {
	var s snapshot
	sig := propsChanged(map[string]any{"host-vcu-current-gearlev": propStruct(int32(3))})
	if applySignal(&s, sig, false) || s.gearOK {
		t.Fatal("短横线属性名不应再匹配")
	}
}

// 充电状态类属性才唤醒采集；电流这种连续量不唤醒。
func TestSigChargeState(t *testing.T) {
	if !sigChargeState(propsChanged(map[string]any{
		"host_mcu_charging_state": propStruct(int32(2)),
	})) {
		t.Fatal("mcu 状态变化应唤醒采集")
	}
	if sigChargeState(propsChanged(map[string]any{
		"host_echarge_cur": propStruct([]float64{2, 2, 100, 200}),
	})) {
		t.Fatal("电流是连续量，不应唤醒采集")
	}
	if sigChargeState(nil) {
		t.Fatal("nil 信号不应唤醒")
	}
}
