//go:build darwin || windows

package main

import (
	"runtime"
	"strings"
)

const (
	registrationTooltipZH = "仅显示后台内核的登录登记，不代表当前正在转发"
	registrationTooltipEN = "Sign-in registration only; this does not indicate whether forwarding is running"
	servicesTooltipZH     = "展开查看所有服务的当前线路"
	servicesTooltipEN     = "Show the current routes for all services"
)

func (t *tray) setConnectionCopy(st *status, err error, registration string) {
	t.transientInfo = nil
	t.connectionCopy = func(paintInfo bool) { t.renderConnection(st, err, registration, paintInfo) }
	t.connectionCopy(true)
}

func (t *tray) redrawConnectionCopy() {
	if t.connectionCopy != nil {
		t.connectionCopy(t.transientInfo == nil)
	}
	if t.transientInfo != nil {
		t.setInfo(t.transientInfo())
	}
}

func (t *tray) setLocalizedInfo(copy func() string) {
	t.transientInfo = copy
	t.setInfo(copy())
}

// Redraw using the last verified poll result. In particular, a language change
// does not run bootstrap, read configuration, or check LaunchAgent ownership.
func (t *tray) renderConnection(st *status, err error, registration string, paintInfo bool) {
	if t.mRegistration != nil {
		t.mRegistration.SetTitle(trayDiagnostic(registration))
		t.mRegistration.SetTooltip(trayCopy(registrationTooltipZH, registrationTooltipEN))
	}
	t.mServices.SetTooltip(trayCopy(servicesTooltipZH, servicesTooltipEN))
	if err != nil {
		msg := trayCopy("未连接：", "Disconnected: ") + trayConnectionReason(err)
		if t.settings.configErr != nil {
			msg = trayCopy("配置不可用：", "Configuration unavailable: ") + trayReason(t.settings.configErr)
		} else if !isUnauthorizedError(err) {
			if t.settings.tokenErr != nil && !(runtime.GOOS == "windows" && t.bootstrapNotice != "") {
				msg = trayCopy("未连接：", "Disconnected: ") + trayReason(t.settings.tokenErr)
			}
			if t.bootstrapNotice != "" {
				msg = trayDiagnostic(t.bootstrapNotice)
			}
		}
		if t.keepAuthenticated && t.activeGeneration == "" && t.settings.configErr == nil {
			msg += "\n" + trayCopy(darwinColdPortHelp, darwinColdPortHelpEN)
		}
		if paintInfo {
			t.setInfo(msg)
		}
		for _, m := range t.mGroups {
			m.Hide()
		}
		t.mServices.Hide()
		t.mRetry.Show()
		t.panelTap.target.Store(nil)
		t.mPanel.Disable()
		t.mReload.Disable()
		t.setIconTooltip(msg)
		return
	}

	ver := st.Version
	if ver == "" {
		ver = trayCopy("未核实", "version unverified")
	}
	pending := ""
	if len(st.PendingRestart) > 0 || (t.keepAuthenticated && t.clientSettingsChanged()) {
		pending = trayCopy(" · 有设置待重启", " · Settings pending restart")
	}
	if paintInfo {
		t.mInfo.SetTitle(trayCopy("后台内核 · ", "Background service · ") + ver + pending)
		t.mInfo.SetTooltip(st.ConfigPath)
	}
	t.mRetry.Hide()
	t.mPanel.Enable()
	if runtime.GOOS == "windows" {
		t.panelTap.target.Store(t.mPanel.item)
	}
	t.mReload.Enable()

	tips := []string{"Linkgate " + ver, servicesSummary(st.Groups)}
	seen := make(map[string]bool, len(st.Groups))
	for _, g := range st.Groups {
		line := groupSummary(g)
		tips = append(tips, line)
		seen[g.Name] = true
		m := t.serviceRows[g.Name]
		if m == nil {
			m = wrapTrayMenu(t.mServices.item.AddSubMenuItem(truncate(line, 72), groupTooltip(g)), truncate(line, 72), groupTooltip(g))
			m.Disable()
			t.serviceRows[g.Name] = m
		}
		m.SetTitle(truncate(line, 72))
		m.SetTooltip(groupTooltip(g))
		m.Show()
	}
	for name, m := range t.serviceRows {
		if !seen[name] {
			m.Hide()
		}
	}
	if len(st.Groups) > detailedServiceRows {
		for _, m := range t.mGroups {
			m.Hide()
		}
		t.mServices.SetTitle(servicesSummary(st.Groups))
		t.mServices.Show()
	} else {
		t.mServices.Hide()
		for i, m := range t.mGroups {
			if i == 0 && len(st.Groups) == 0 {
				m.SetTitle(trayCopy("暂无服务 · 在面板中添加", "No services · Add one in the panel"))
				m.SetTooltip("")
				m.Show()
			} else if i < len(st.Groups) {
				m.SetTitle(truncate(groupSummary(st.Groups[i]), 72))
				m.SetTooltip(groupTooltip(st.Groups[i]))
				m.Show()
			} else {
				m.Hide()
			}
		}
	}
	t.setIconTooltip(strings.Join(tips, "\n"))
}
