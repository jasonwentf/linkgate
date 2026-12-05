//go:build darwin || windows

package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"linkgate/internal/app"
)

func TestLinkgateReleaseURL(t *testing.T) {
	const official = "https://github.com/jasonwentf/linkgate/releases"
	for _, raw := range []string{official, official + "/", official + "/tag/v1.2.3", official + "/tag/1.2.3"} {
		if !isLinkgateReleaseURL(raw) {
			t.Errorf("rejected official URL %q", raw)
		}
	}
	for _, raw := range []string{
		"http://github.com/jasonwentf/linkgate/releases",
		"https://example.test/jasonwentf/linkgate/releases",
		"https://github.com.example.test/jasonwentf/linkgate/releases",
		"https://github.com@evil.test/jasonwentf/linkgate/releases",
		"https://user@github.com/jasonwentf/linkgate/releases",
		"https://github.com:443/jasonwentf/linkgate/releases",
		"https://github.com/other/linkgate/releases",
		official + "/../issues",
		official + "/download/v1.2.3/file.exe",
		official + "/tag/%761.2.3",
		official + "/tag/v1.2.3%2F..",
		official + "?redirect=https://example.test",
	} {
		if isLinkgateReleaseURL(raw) {
			t.Errorf("accepted non-release URL %q", raw)
		}
	}
}

func TestTrayUpdateAsyncCheck(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("X-Linkgate-Token") != "test-token" {
			t.Error("missing authentication")
		}
		switch r.URL.Path {
		case updateAPIPath + "check":
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"state":"checking"}`)
		case updateAPIPath + "status":
			_, _ = io.WriteString(w, `{"state":"available","latest":"1.2.3","release_url":"https://github.com/jasonwentf/linkgate/releases/tag/v1.2.3","asset_ready":false}`)
		default:
			t.Error("invalid path")
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	c := client{base: server.URL, token: "test-token", http: newLocalHTTPClient(1500 * time.Millisecond)}
	s := checkTrayUpdates(ctx, c)
	if c.http.Timeout != 1500*time.Millisecond || updateHTTPTimeout != 10*time.Second {
		t.Fatal("update and status client timeout must remain separate")
	}
	if s.State != "available" || s.Latest != "1.2.3" || s.ReleaseURL == "" {
		t.Fatalf("unexpected result: %+v", s)
	}
	info, release := s.menuText()
	if info != "有新版 v1.2.3 · 新版已发布，安装包准备中" || release != "打开发布页 v1.2.3" {
		t.Fatalf("info=%q release=%q", info, release)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := []string{"POST " + updateAPIPath + "check", "GET " + updateAPIPath + "status"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls %v, want %v", calls, want)
	}
}

func TestTrayUpdateCachedFailuresAndMenuStates(t *testing.T) {
	for _, tt := range []struct {
		name   string
		code   int
		body   string
		state  string
		phrase string
	}{
		{"cached", 200, `{"state":"uptodate"}`, "uptodate", "已是最新"},
		{"accepted", 202, `{"state":"checking"}`, "checking", "正在检查…"},
		{"rate limited", 429, ``, "error", "限流"},
		{"upstream error", 200, `{"state":"error","error":{"kind":"network","message":"DNS 查询失败"}}`, "error", "网络错误：DNS 查询失败"},
		{"server error", 500, ``, "error", "其他错误：管理接口返回 HTTP 500"},
		{"invalid JSON", 200, `{`, "error", "无法读取"},
		{"invalid release URL", 200, `{"state":"available","latest":"v1.2.3","release_url":"file:///tmp/link"}`, "error", "缺少有效的版本或发布页链接"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(tt.code)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer server.Close()
			c := client{base: server.URL, http: server.Client()}
			s, delay := requestTrayUpdate(context.Background(), c, http.MethodPost, "check")
			info, release := s.menuText()
			if s.State != tt.state || !strings.Contains(info, tt.phrase) || release != "" {
				t.Fatalf("state=%s info=%q release=%q", s.State, info, release)
			}
			if tt.code == 202 && delay != 2*time.Second {
				t.Fatalf("Retry-After ignored: %v", delay)
			}
		})
	}
}

type testTrayUpdateInstaller struct{}

func (testTrayUpdateInstaller) Channel() app.UpdateChannel                      { return app.UpdateWindowsInno }
func (testTrayUpdateInstaller) Available(localSettings, trayUpdateStatus) error { return nil }
func (testTrayUpdateInstaller) Start(context.Context, localSettings, trayUpdateSelection) error {
	return nil
}

func TestTrayUpdateInstallRequiresMatchingSignedTransaction(t *testing.T) {
	previous := platformUpdateInstaller
	platformUpdateInstaller = testTrayUpdateInstaller{}
	defer func() { platformUpdateInstaller = previous }()
	candidate := app.UpdateCandidate{Channel: app.UpdateWindowsInno, Version: "1.2.3", Trust: app.UpdateTrustSigned}
	s := trayUpdateStatus{State: "available", Latest: "1.2.3", InstallMethod: "inno",
		Download:    &app.UpdateDownloadStatus{State: "verified", Candidate: &candidate},
		Transaction: &app.UpdateTransactionStatus{ID: "selected", Phase: app.UpdateVerified, Candidate: candidate}}
	if action, _ := s.action(localSettings{}); action != "install" {
		t.Fatal(action)
	}
	s.Transaction.Candidate.Version = "1.2.4"
	if action, _ := s.action(localSettings{}); action == "install" {
		t.Fatal("mismatched transaction was actionable")
	}
	s.Transaction.Candidate = candidate
	s.Transaction.Candidate.Trust = app.UpdateTrustSHA256
	if action, _ := s.action(localSettings{}); action == "install" {
		t.Fatal("checksum-only transaction was actionable")
	}
	text := updateConfirmationText(trayUpdateSelection{Version: candidate.Version}, 7)
	if !strings.Contains(text, "将中断正在转发请求") || !strings.Contains(text, "当前在途：7") || !strings.Contains(text, "v1.2.3") {
		t.Fatal(text)
	}
}

func TestTrayUpdatePollingHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Error("unexpected poll after cancellation")
		}
		w.Header().Set("Retry-After", "20")
		w.WriteHeader(http.StatusAccepted)
		w.(http.Flusher).Flush()
		cancel()
	}))
	defer server.Close()
	s := pollTrayUpdate(ctx, client{base: server.URL, http: server.Client()})
	if s.State != "error" || s.Error == nil || s.Error.Kind != "timeout" && s.Error.Kind != "network" {
		t.Fatalf("unexpected cancellation result: %+v", s)
	}
}
