//go:build darwin || windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"linkgate/internal/app"
)

// Platform hooks keep download/status universal and all executable actions local.
// Selection is immutable from the confirmation dialog through the helper's lock.
type trayUpdateSelection struct {
	TransactionID string
	Version       string
	InstallMethod string
	Channel       app.UpdateChannel
}

type trayUpdateInstaller interface {
	Channel() app.UpdateChannel
	Available(localSettings, trayUpdateStatus) error
	Start(context.Context, localSettings, trayUpdateSelection) error
}

var (
	platformUpdateInstaller trayUpdateInstaller
	platformUpdateEarlyMain = func() bool { return false }
	platformConfirmUpdate   = func(context.Context, trayUpdateSelection, int) (bool, error) {
		return false, errors.New("当前平台尚未接入本机更新确认")
	}
)

func (s trayUpdateStatus) installing() bool {
	if s.LocalAction == "handoff" {
		return true
	}
	if s.Transaction == nil {
		return false
	}
	switch s.Transaction.Phase {
	case app.UpdateSnapshotReady, app.UpdateSwitching, app.UpdateVerifying, app.UpdateRestoring, app.UpdateManualRepair:
		return true
	}
	return false
}

func (s trayUpdateStatus) downloading() bool {
	return s.Download != nil && s.Download.State == "downloading"
}

// eligibility runs the platform ownership/qualification check once per decision.
func (s trayUpdateStatus) eligibility(settings localSettings, connected bool) (action, label, notice string) {
	if !connected || s.LocalAction != "" || s.installing() {
		return "", "", ""
	}
	if s.downloading() {
		return "cancel", "取消下载", ""
	}
	verified := s.Transaction != nil && s.Transaction.Phase == app.UpdateVerified
	if !verified && s.State != "available" {
		return "", "", ""
	}
	installer := platformUpdateInstaller
	if installer == nil {
		return "", "", ""
	}
	var err error
	if scoped, ok := installer.(interface {
		QualifiedAction(localSettings, trayUpdateStatus, bool) error
	}); ok {
		err = scoped.QualifiedAction(settings, s, verified)
	} else {
		err = installer.Available(settings, s)
	}
	if err != nil {
		return "", "", err.Error()
	}
	if verified {
		candidate := s.Transaction.Candidate
		if candidate.Trust != app.UpdateTrustSigned {
			return "", "", "此包仅通过 SHA256 损坏检查，未认证发布者；请使用官方发布页"
		}
		if candidate.Channel != installer.Channel() || s.Download == nil || s.Download.State != "verified" || s.Download.Candidate == nil || *s.Download.Candidate != candidate {
			return "", "", ""
		}
		if ready, ok := installer.(interface{ Ready() error }); ok {
			if err := ready.Ready(); err != nil {
				return "", "", err.Error()
			}
		}
		return "install", "安装并重启 v" + candidate.Version + "…", ""
	}
	if s.AssetReady == nil || *s.AssetReady {
		return "download", "下载更新", ""
	}
	return "", "", ""
}

func (s trayUpdateStatus) action(settings localSettings) (string, string) {
	action, label, _ := s.eligibility(settings, true)
	return action, label
}

func localTrayTransaction(s trayUpdateStatus, settings localSettings) trayUpdateStatus {
	if settings.dataDir == "" {
		return s
	}
	j, err := app.ReadUpdateJournal(settings.dataDir)
	if err != nil || j == nil {
		return s
	}
	s.Transaction = &app.UpdateTransactionStatus{ID: j.ID, Phase: j.Phase, Candidate: j.Verified.Candidate, RollbackAttempts: j.RollbackAttempts, UpdatedAt: j.UpdatedAt, Failure: j.Failure}
	if j.Phase == app.UpdateVerified && (s.Download == nil || s.Download.State == "idle") {
		candidate := j.Verified.Candidate
		s.Download = &app.UpdateDownloadStatus{State: "verified", Candidate: &candidate}
	}
	if s.LocalAction == "handoff" && j.Phase != app.UpdateVerified {
		s.LocalAction = ""
	}
	return s
}

func refreshTrayUpdate(ctx context.Context, c client, previous trayUpdateStatus, settings localSettings, connected bool) trayUpdateStatus {
	if !connected {
		return localTrayTransaction(previous, settings)
	}
	c.http = c.withTimeout(3 * time.Second)
	defer c.http.CloseIdleConnections()
	next, _ := requestTrayUpdate(ctx, c, http.MethodGet, "status")
	if next.State == "error" && next.Error != nil && next.Error.Kind == "network" {
		return localTrayTransaction(previous, settings) // Kernel downtime is expected during a switch.
	}
	if next.Latest == "" {
		next.Latest, next.ReleaseURL = previous.Latest, previous.ReleaseURL
	}
	if next.InstallMethod == "" {
		next.InstallMethod = previous.InstallMethod
	}
	if previous.LocalAction == "handoff" || previous.LocalAction == "cancel" && next.downloading() {
		next.LocalAction = previous.LocalAction
	}
	if previous.Notice != "" {
		next.Notice = previous.Notice
	}
	return localTrayTransaction(next, settings)
}

func requestTrayDownload(ctx context.Context, c client, method string, channel app.UpdateChannel) (*app.UpdateDownloadStatus, error) {
	var body io.Reader
	if method == http.MethodPost {
		data, _ := json.Marshal(map[string]app.UpdateChannel{"channel": channel})
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.base+updateAPIPath+"download", body)
	if err != nil {
		return nil, errors.New("更新管理接口地址无效")
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.doAuthenticated(request)
	if err != nil {
		return nil, errors.New("无法连接更新管理接口；未停止服务")
	}
	defer response.Body.Close()
	var result struct {
		Download *app.UpdateDownloadStatus `json:"download"`
	}
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("更新请求未接受（HTTP %d）；请重新检查后重试", response.StatusCode)
	}
	if json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result) != nil || result.Download == nil {
		return nil, errors.New("内核未返回有效下载状态")
	}
	return result.Download, nil
}

func runTrayUpdateAction(ctx context.Context, c client, settings localSettings, s trayUpdateStatus, action string) trayUpdateStatus {
	s.LocalAction, s.Notice = "", ""
	c.http = c.withTimeout(updateHTTPTimeout)
	defer c.http.CloseIdleConnections()
	switch action {
	case "download", "cancel":
		method := http.MethodPost
		if action == "cancel" {
			method = http.MethodDelete
		}
		var channel app.UpdateChannel
		if platformUpdateInstaller != nil {
			channel = platformUpdateInstaller.Channel()
		}
		download, err := requestTrayDownload(ctx, c, method, channel)
		if err != nil {
			s.Notice = err.Error()
			return s
		}
		s.Download = download
		if action == "cancel" && download.State == "downloading" {
			s.LocalAction = "cancel"
		}
		return localTrayTransaction(s, settings)
	case "install":
		// Refresh both views immediately before showing a dialog, and freeze the exact
		// ID/version shown in it. Changes during the dialog are rejected by the helper.
		if s.Transaction == nil {
			return s
		}
		selected := trayUpdateSelection{TransactionID: s.Transaction.ID, Version: s.Transaction.Candidate.Version, InstallMethod: s.InstallMethod, Channel: platformUpdateInstaller.Channel()}
		var live struct {
			Inflight *struct {
				Global *int `json:"global"`
			} `json:"inflight"`
		}
		if c.do(http.MethodGet, "/__linkgate/v1/status", nil, &live) != nil || live.Inflight == nil || live.Inflight.Global == nil || *live.Inflight.Global < 0 {
			s.Notice = "无法读取当前在途请求数，未开始安装；请恢复管理连接后重试"
			return s
		}
		yes, err := platformConfirmUpdate(ctx, selected, *live.Inflight.Global)
		if err != nil {
			s.Notice = err.Error()
			return s
		}
		if !yes {
			s.Notice = "已取消安装 · 原服务继续运行"
			return s
		}
		if err = platformUpdateInstaller.Start(ctx, settings, selected); err != nil {
			s.Notice = err.Error()
			return s
		}
		s.LocalAction = "handoff"
		return s // Do not quit! Configure must sample the original running tray.
	}
	return s
}

func updateReleaseLink(s trayUpdateStatus) string {
	if isLinkgateReleaseURL(s.ReleaseURL) {
		return s.ReleaseURL
	}
	return ""
}

func updateConfirmationText(selected trayUpdateSelection, inflight int) string {
	return fmt.Sprintf("安装 Linkgate v%s 并重启？\n\n将中断正在转发请求。当前在途：%d（确认后数量仍可能变化）。\n\n保持原登录自启选项；失败时从本机离线快照恢复。", strings.TrimPrefix(selected.Version, "v"), inflight)
}
