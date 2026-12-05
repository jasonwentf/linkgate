//go:build darwin || windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"linkgate/internal/app"
)

const (
	updateAPIPath       = "/__linkgate/v1/update/"
	updateHTTPTimeout   = 10 * time.Second
	updateCheckDeadline = 20 * time.Second // The kernel's background check can take up to 15 seconds.
)

type trayUpdateStatus struct {
	State         string                       `json:"state"`
	Latest        string                       `json:"latest"`
	ReleaseURL    string                       `json:"release_url"`
	AssetReady    *bool                        `json:"asset_ready"`
	Error         *trayUpdateError             `json:"error"`
	Message       string                       `json:"message"`
	InstallMethod string                       `json:"install_method"`
	Download      *app.UpdateDownloadStatus    `json:"download,omitempty"`
	Transaction   *app.UpdateTransactionStatus `json:"transaction,omitempty"`
	LocalAction   string                       `json:"-"`
	Notice        string                       `json:"-"`
}

type trayUpdateError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

func updateFailure(kind, message string) trayUpdateStatus {
	return trayUpdateStatus{State: "error", Error: &trayUpdateError{Kind: kind, Message: message}}
}

func (s trayUpdateStatus) menuText() (string, string) {
	if info, ok := s.workflowMenuText(); ok {
		release := ""
		if isLinkgateReleaseURL(s.ReleaseURL) {
			release = "打开发布页"
		}
		return info, release
	}
	switch s.State {
	case "checking":
		return "正在检查…", ""
	case "uptodate":
		if s.Message != "" {
			return "已是最新 · " + s.Message, ""
		}
		return "已是最新", ""
	case "available":
		v := "v" + strings.TrimPrefix(s.Latest, "v")
		text := "有新版 " + v
		if s.AssetReady != nil && !*s.AssetReady {
			text += " · 新版已发布，安装包准备中"
		}
		return text, "打开发布页 " + v
	case "error":
		label := "其他错误"
		message := "未收到错误详情"
		if s.Error != nil {
			switch s.Error.Kind {
			case "network", "timeout":
				label = "网络错误"
			case "ratelimit":
				label = "限流"
			}
			if s.Error.Message != "" {
				message = strings.Join(strings.Fields(s.Error.Message), " ")
			}
		}
		return "检查失败 · " + label + "：" + message, ""
	default:
		return "", ""
	}
}

func checkTrayUpdates(ctx context.Context, c client) trayUpdateStatus {
	ctx, cancel := context.WithTimeout(ctx, updateCheckDeadline)
	defer cancel()
	c.http = newLocalHTTPClient(updateHTTPTimeout)
	defer c.http.CloseIdleConnections()
	return pollTrayUpdate(ctx, c)
}

func pollTrayUpdate(ctx context.Context, c client) trayUpdateStatus {
	method, path := http.MethodPost, "check"
	for {
		s, delay := requestTrayUpdate(ctx, c, method, path)
		if s.State != "checking" {
			return s
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return updateFailure("timeout", "等待内核返回更新结果超时")
		case <-timer.C:
		}
		method, path = http.MethodGet, "status"
	}
}

var linkgateReleasePath = regexp.MustCompile(`^/jasonwentf/linkgate/releases(?:/|/tag/v?[0-9]+\.[0-9]+\.[0-9]+)?$`)

func isLinkgateReleaseURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, "github.com") && u.User == nil &&
		!u.ForceQuery && u.RawQuery == "" && u.Fragment == "" && u.EscapedPath() == u.Path && linkgateReleasePath.MatchString(u.Path)
}

func requestTrayUpdate(ctx context.Context, c client, method, path string) (trayUpdateStatus, time.Duration) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+updateAPIPath+path, nil)
	if err != nil {
		return updateFailure("parse", "管理接口地址无效"), 0
	}
	req.Header.Set("X-Linkgate-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return updateFailure("network", "无法连接内核或请求超时"), 0
	}
	defer resp.Body.Close()
	delay := time.Second
	if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
		// Bound the hint to the workflow's already-running deadline (and avoid duration overflow).
		delay = time.Duration(min(n, int(updateCheckDeadline/time.Second))) * time.Second
	}
	switch {
	case method == http.MethodPost && resp.StatusCode == http.StatusAccepted:
		return trayUpdateStatus{State: "checking"}, delay
	case resp.StatusCode == http.StatusTooManyRequests:
		return updateFailure("ratelimit", "请求过于频繁，请稍后再试"), 0
	case resp.StatusCode == http.StatusUnauthorized:
		return updateFailure("server", "管理令牌未就绪或不匹配"), 0
	case resp.StatusCode == http.StatusNotFound:
		return updateFailure("server", "当前内核不支持检查更新"), 0
	case resp.StatusCode != http.StatusOK:
		return updateFailure("server", fmt.Sprintf("管理接口返回 HTTP %d", resp.StatusCode)), 0
	}
	var s trayUpdateStatus
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&s); err != nil {
		return updateFailure("parse", "无法读取内核返回的更新结果"), 0
	}
	switch s.State {
	case "idle", "checking", "uptodate", "error":
	case "available":
		if s.Latest == "" || !isLinkgateReleaseURL(s.ReleaseURL) {
			return updateFailure("parse", "新版信息缺少有效的版本或发布页链接"), 0
		}
	default:
		return updateFailure("parse", "内核未返回有效的更新状态"), 0
	}
	return s, delay
}
