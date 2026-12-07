package main

import "testing"

// 充电判定只有一条规则：mcu∈{1,2} 或 gun=2 命中即为充电中，
// 电流只在两条状态量都读不到时兜底。充电让出与充电页共用本函数。
func TestChargeRaw(t *testing.T) {
	cases := []struct {
		name  string
		mcu   int32
		okMcu bool
		gun   int32
		okGun bool
		cur   float64
		okCur bool
		want  bool
	}{
		{"mcu=2 充电中", 2, true, 0, true, 0, true, true},
		{"mcu=1 也按充电中", 1, true, 0, true, 0, true, true},
		{"mcu=3 完成", 3, true, 0, true, 0, true, false},
		{"gun=2 充电中", 0, true, 2, true, 0, true, true},
		{"gun=1 只插枪", 0, true, 1, true, 0, true, false},
		{"状态量读到且为 0：有电流也不兜底", 0, true, 0, true, 12, true, false},
		{"两条都读不到 + 有电流：兜底", 0, false, 0, false, 12, true, true},
		{"两条都读不到 + 无电流", 0, false, 0, false, 0, true, false},
	}
	for _, c := range cases {
		if got := chargeRaw(c.mcu, c.okMcu, c.gun, c.okGun, c.cur, c.okCur); got != c.want {
			t.Errorf("%s: chargeRaw = %v，想要 %v", c.name, got, c.want)
		}
	}
}
