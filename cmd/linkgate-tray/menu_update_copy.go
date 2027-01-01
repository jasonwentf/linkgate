//go:build darwin || windows

package main

import (
	"fmt"
	"strings"

	"linkgate/internal/app"
)

type trayUpdateMenu struct {
	status              trayUpdateStatus
	action, label, note string
	releaseFailed       bool
}

func (t *tray) showUpdate(s trayUpdateStatus) {
	action, label, note := s.eligibility(t.updateSettings(), t.connected)
	t.lastUpdate = trayUpdateMenu{status: s, action: action, label: label, note: note}
	t.renderUpdate(t.lastUpdate)
}

// Render an already qualified action. Language changes never rerun the update
// installer’s ownership checks or read the update journal.
func (t *tray) renderUpdate(view trayUpdateMenu) {
	s := view.status
	info, release := s.menuText()
	if !t.connected || s.State == "checking" || s.installing() || s.downloading() || s.LocalAction != "" {
		t.mUpdate.Disable()
	} else {
		t.mUpdate.Enable()
	}
	if view.releaseFailed {
		t.mUpdateInfo.SetTitle(trayCopy("无法打开发布页，请重试", "Couldn’t open the release page. Try again."))
	} else {
		t.mUpdateInfo.SetTitle(truncate(info, 88))
	}
	t.mUpdateInfo.SetTooltip(info)
	if info == "" {
		t.mUpdateInfo.Hide()
	} else {
		t.mUpdateInfo.Show()
	}
	label, note := view.label, trayDiagnostic(view.note)
	if trayEnglish.Load() {
		switch view.action {
		case "cancel":
			label = "Cancel Download"
		case "download":
			label = "Download Update"
		case "install":
			label = "Install and Restart v" + s.Transaction.Candidate.Version + "…"
		}
	}
	if label != "" {
		t.mUpdateAction.SetTitle(label)
		t.mUpdateAction.Show()
	} else {
		t.mUpdateAction.Hide()
	}
	if note != "" {
		t.mUpdateNote.SetTitle(truncate(note, 88))
		t.mUpdateNote.SetTooltip(note)
		t.mUpdateNote.Show()
	} else {
		t.mUpdateNote.Hide()
	}
	if release == "" {
		t.mRelease.Hide()
	} else {
		t.mRelease.SetTitle(release)
		t.mRelease.SetTooltip(trayCopy("在默认浏览器打开发布页", "Open the release page in your default browser"))
		t.mRelease.Show()
	}
}

func (s trayUpdateStatus) menuText() (string, string) {
	if info, ok := s.workflowMenuText(); ok {
		release := ""
		if isLinkgateReleaseURL(s.ReleaseURL) {
			release = trayCopy("打开发布页", "Open Release Page")
		}
		return info, release
	}
	switch s.State {
	case "checking":
		return trayCopy("正在检查…", "Checking for updates…"), ""
	case "uptodate":
		if s.Message != "" {
			return trayCopy("已是最新 · ", "Up to date · ") + trayDiagnostic(s.Message), ""
		}
		return trayCopy("已是最新", "Up to date"), ""
	case "available":
		v := "v" + strings.TrimPrefix(s.Latest, "v")
		text := trayCopy("有新版 ", "Update available: ") + v
		if s.AssetReady != nil && !*s.AssetReady {
			text += trayCopy(" · 新版已发布，安装包准备中", " · Installer not yet available")
		}
		return text, trayCopy("打开发布页 ", "Open Release Page for ") + v
	case "error":
		label := trayCopy("其他错误", "Other error")
		message := trayCopy("未收到错误详情", "No error details received")
		if s.Error != nil {
			switch s.Error.Kind {
			case "network", "timeout":
				label = trayCopy("网络错误", "Network error")
			case "ratelimit":
				label = trayCopy("限流", "Rate limited")
			}
			if s.Error.Message != "" {
				message = strings.Join(strings.Fields(trayDiagnostic(s.Error.Message)), " ")
			}
		}
		return trayCopy("检查失败 · ", "Update check failed · ") + label + trayCopy("：", ": ") + message, ""
	default:
		return "", ""
	}
}

func (s trayUpdateStatus) workflowMenuText() (string, bool) {
	if s.LocalAction != "" {
		switch s.LocalAction {
		case "confirm":
			return trayCopy("读取在途数并等待本机确认…", "Checking in-flight requests and awaiting confirmation…"), true
		case "handoff":
			return trayCopy("已交给本机执行器；正在预检和采样原运行状态…", "The update helper is checking the current installation…"), true
		case "cancel":
			return trayCopy("正在取消下载；原服务继续运行…", "Canceling download; forwarding continues…"), true
		case "download":
			return trayCopy("正在请求下载…", "Requesting download…"), true
		}
	}
	if s.Notice != "" {
		return trayDiagnostic(s.Notice), true
	}
	if s.Transaction != nil && (s.Transaction.Phase != app.UpdateCommitted && s.Transaction.Phase != app.UpdateRestored || s.State != "available" || s.Latest == s.Transaction.Candidate.Version) {
		version := "v" + s.Transaction.Candidate.Version
		switch s.Transaction.Phase {
		case app.UpdateSnapshotReady:
			return fmt.Sprintf(trayCopy("更新 %s · 离线快照已就绪", "Updating to %s · Offline snapshot ready"), version), true
		case app.UpdateSwitching:
			return fmt.Sprintf(trayCopy("更新 %s · 正在切换，将中断转发请求", "Updating to %s · Switching versions; forwarding will be interrupted"), version), true
		case app.UpdateVerifying:
			return fmt.Sprintf(trayCopy("更新 %s · 正在核验版本、配置和原令牌健康", "Updating to %s · Verifying version, configuration, and original token"), version), true
		case app.UpdateRestoring:
			return trayCopy("更新失败 · 正在从离线快照恢复原版本", "Update failed · Restoring the original version from the offline snapshot"), true
		case app.UpdateCommitted:
			return fmt.Sprintf(trayCopy("更新成功 · %s 已通过健康验收", "Update complete · %s passed health checks"), version), true
		case app.UpdateRestored:
			return trayCopy("更新未提交 · 原版本及运行状态已恢复并核验", "Update not applied · Original version and running state restored and verified"), true
		case app.UpdateManualRepair:
			return trayCopy("更新未完成 · 需要手工修复；请保留更新快照，不要重复安装", "Update incomplete · Manual repair required. Keep the update snapshot and don’t reinstall."), true
		}
	}
	if s.Download != nil {
		switch s.Download.State {
		case "downloading":
			if s.Download.Total > 0 {
				return fmt.Sprintf(trayCopy("正在下载 · %d%%（%.1f / %.1f MiB）", "Downloading · %d%% (%.1f / %.1f MiB)"), min(100, s.Download.Received*100/s.Download.Total), float64(s.Download.Received)/(1<<20), float64(s.Download.Total)/(1<<20)), true
			}
			return trayCopy("正在下载 · 读取官方校验清单…", "Downloading · Reading the official checksum list…"), true
		case "verified":
			if s.Download.Candidate != nil {
				return trayCopy("已下载并校验 · v", "Downloaded and verified · v") + s.Download.Candidate.Version, true
			}
		case "canceled":
			return trayCopy("下载已取消 · 原服务未中断", "Download canceled · Forwarding was not interrupted"), true
		case "error":
			if s.Download.Error != nil {
				return trayCopy("下载失败 · ", "Download failed · ") + trayDownloadErrorKind(s.Download.Error.Kind) + trayCopy("；可重新检查后重试", ". Check again to retry."), true
			}
		}
	}
	return "", false
}

func trayDownloadErrorKind(kind string) string {
	if trayEnglish.Load() {
		if label, ok := trayDownloadErrorLabels[kind]; ok {
			return label
		}
	}
	return kind
}

var trayDownloadErrorLabels = map[string]string{
	"archive":            "Invalid archive",
	"asset_unavailable":  "Installer unavailable",
	"busy":               "Another update operation is in progress",
	"canceled":           "Canceled",
	"candidate":          "Invalid update candidate",
	"channel":            "Unsupported update channel",
	"check_required":     "Check for updates first",
	"checksum_format":    "Invalid checksum list",
	"digest":             "Checksum did not match",
	"incomplete":         "Incomplete download",
	"journal":            "Could not read update history",
	"managed_externally": "Managed by another installer",
	"manifest":           "Invalid update manifest",
	"network":            "Network error",
	"quota":              "Not enough space for the update",
	"ratelimit":          "Rate limited",
	"redirect":           "Unexpected download redirect",
	"selection":          "The selected release changed or is no longer available",
	"server":             "Download server error",
	"signature_required": "Required signature is missing or invalid",
	"size":               "Unexpected download size",
	"storage":            "Could not access local update storage",
	"timeout":            "Timed out",
	"transaction_active": "An update is already in progress",
}
