package main

import (
	"testing"

	"github.com/godbus/dbus/v5"
)

func sigProps(props map[string]any) map[string]dbus.Variant {
	m := make(map[string]dbus.Variant, len(props))
	for k, v := range props {
		m[k] = dbus.MakeVariant(propStruct(v))
	}
	return m
}

// 充电中：电流/电压/SOC/续航/剩余时间/时长都从信号直接刷新，功率按 U×I 重算。
func TestChargeSignalValuesWhileCharging(t *testing.T) {
	ch := &chargeInfo{on: true, volt: 300, cur: 10, power: 3}
	props := sigProps(map[string]any{
		"host_echarge_cur":           []float64{2, 2, 143.7, 543.7, 543.7},
		"host_echarge_voltage":       []float64{2, 2, 384.4},
		"host_vcu_bms_socdisp":       int32(67),
		"host_vcu_dstbat_disp":       int32(389),
		"host_echarge_limit_time":    int32(30),
		"host_icm_charging_duration": int32(42),
	})
	if !chargeSignalValues(ch, props) {
		t.Fatal("没有报告变化")
	}
	if ch.cur != 143.7 || ch.volt != 384.4 {
		t.Fatalf("cur/volt = %v/%v，想要 143.7/384.4", ch.cur, ch.volt)
	}
	if ch.power < 55.2 || ch.power > 55.3 {
		t.Fatalf("power = %v，想要 ≈55.24", ch.power)
	}
	if ch.soc != 67 || ch.rangeKm != 389 || ch.leftMin != 30 || ch.durMin != 42 {
		t.Fatalf("soc/range/left/dur = %d/%d/%d/%d", ch.soc, ch.rangeKm, ch.leftMin, ch.durMin)
	}
}

// 未充电时电流/电压是占位数组（100V/100A），不能采信；SOC 这类仍可更新。
func TestChargeSignalValuesIdleIgnoresPlaceholder(t *testing.T) {
	ch := &chargeInfo{on: false, volt: 0, cur: 0}
	props := sigProps(map[string]any{
		"host_echarge_cur":     []float64{0, 100},
		"host_echarge_voltage": []float64{0, 100},
		"host_vcu_bms_socdisp": int32(51),
	})
	chargeSignalValues(ch, props)
	if ch.cur != 0 || ch.volt != 0 {
		t.Fatalf("未充电时不应采信电流/电压：cur=%v volt=%v", ch.cur, ch.volt)
	}
	if ch.soc != 51 {
		t.Fatalf("soc = %d，想要 51", ch.soc)
	}
}
