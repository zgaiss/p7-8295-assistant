package main

// 原厂弹窗避让：D-Bus 胶水层。
//
// 复用 busCtx 已经建立的那条 ECluster 连接：
//   - PropertiesChanged 事件负责「按键/OSD/ACC tips/门/档位/雷达/菜单/来电」的低延迟触发；
//   - 500ms 轮询负责参考实现里「值变了但不发事件」的路径（雷达视图、车门、档位、tips、ACC 灯）。
//
// 只读 D-Bus，不写任何 OEM 文件；bus 断连/长时间无成功读数时状态机自动 fail-open。

import (
	"time"

	"github.com/godbus/dbus/v5"
)

// boxPopupSignal 把一条 PropertiesChanged 喂给状态机。
// 不直接依赖 busCtx，便于在信号线程里调用。
func (b *box) popupSignal(sig *dbus.Signal, now time.Time) {
	if b == nil || b.pop == nil || sig == nil ||
		sig.Name != "org.freedesktop.DBus.Properties.PropertiesChanged" || len(sig.Body) < 2 {
		return
	}
	props, ok := sig.Body[1].(map[string]dbus.Variant)
	if !ok {
		return
	}
	for name, v := range props {
		b.pop.observeProperty(name, v.Value(), now)
	}
}

// watchPopup 轮询兜底。500ms 与参考实现的 rdr/pwr 轮询节拍一致：
// 这些量不是高频数据，但「只改值不发事件」的路径必须靠它兜住。
func watchPopup(c *busCtx, b *box, stop <-chan struct{}) {
	if b == nil || b.pop == nil {
		return
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			pollPopupOnce(c, b, now)
		}
	}
}

func pollPopupOnce(c *busCtx, b *box, now time.Time) {
	if c == nil {
		b.pop.pollFail(now)
		return
	}
	ok := false

	if v, good := c.getI("get_host_eradar_display_state"); good {
		b.pop.observeProperty("host_eradar_display_state", v, now)
		ok = true
	}
	if v, good := c.getI("get_host_mcu_eautopilot_tips_id"); good {
		b.pop.observeProperty("host_mcu_eautopilot_tips_id", v, now)
		ok = true
	}
	if v, good := c.getI("get_host_mcu_eacc_cc_light"); good {
		b.pop.observeProperty("host_mcu_eacc_cc_light", v, now)
		ok = true
	}
	if v, good := c.getI("get_host_vcu_current_gearlev"); good {
		b.pop.observeProperty("host_vcu_current_gearlev", v, now)
		ok = true
	}
	if v, good := c.getI("get_host_egear_n_remind"); good {
		b.pop.observeProperty("host_egear_n_remind", v, now)
		ok = true
	}
	if arr, good := c.getIA("get_host_bcm_door"); good {
		any := false
		for _, v := range arr {
			if v != 0 {
				any = true
				break
			}
		}
		b.pop.observeProperty("host_bcm_door", boolInt(any), now)
		ok = true
	}
	// 这三个属性可能是 JSON 字符串/结构，用 callVal 原样交给解析器。
	for _, method := range []string{
		"get_host_icm_sync_signal",
		"get_host_icm_bluetooth_phone",
	} {
		if v, err := c.callVal(method); err == nil {
			b.pop.observeProperty(method[4:], v, now)
			ok = true
		}
	}

	// 胎压报警灯（低胎压/TPMS 告警，结构体 (iiix) 取第 3 项）：灯亮时左侧让给原厂
	// 胎压面板，paintFrame 不再往左侧画卡片。读不到按「没亮」处理（fail-open）。
	warn := false
	if v, err := c.callVal("get_host_tpms_sysfaultwarn"); err == nil {
		if n, okv := intOf(v); okv {
			warn = n != 0
			ok = true
		}
	}
	b.setTPMSWarn(warn)

	if ok {
		b.pop.pollOK(now)
	} else {
		b.pop.pollFail(now)
	}
}
