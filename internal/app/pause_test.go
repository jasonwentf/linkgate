package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const pauseAPI = "/__linkgate/v1"
const pauseLines = pauseAPI + "/groups/test/upstreams"

type pauseHits struct{ traffic, probes atomic.Int32 }

func pauseUpstream(t *testing.T, label string) (string, *pauseHits) {
	t.Helper()
	hits := new(pauseHits)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			hits.probes.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		hits.traffic.Add(1)
		_, _ = io.WriteString(w, label)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, hits
}

func pauseFixture(t *testing.T, primary, backup string, configured bool) (*ConfigManager, *AdminServer) {
	t.Helper()
	cfg := testConfig(
		UpstreamConfig{Name: "primary", URL: primary, Priority: intPtr(10), Enabled: &configured},
		UpstreamConfig{Name: "backup", URL: backup, Priority: intPtr(20)},
	)
	cfg.Health.Enabled = true
	cfg.Health.SuppressOnRecentSuccess = false
	cfg.Health.Probe = ProbeConfig{Type: "http", Path: "/health", Timeout: Duration{time.Second}}
	cfg.DataDir = t.TempDir()
	cfg.Buffer.TempDir = cfg.DataDir
	cfg.Admin.Listen = freeAddress(t)
	cfg.Groups[0].Listen = freeAddress(t)
	cfg.Groups = append(cfg.Groups, GroupConfig{Name: "other", Listen: freeAddress(t)})
	path := filepath.Join(cfg.DataDir, "config.yaml")
	raw, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return pauseStart(t, path)
}

func pauseStart(t *testing.T, path string) (*ConfigManager, *AdminServer) {
	t.Helper()
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	e, store, events := testEngine(t, cfg)
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	m, err := NewConfigManager(path, cfg, e, store, monitor, events, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	a := NewAdminServer(cfg, e, store, events, path, testLogger())
	a.SetProber(monitor)
	m.SetAdmin(a)
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, a
}

func pauseToggle(a *AdminServer, enabled bool) *httptest.ResponseRecorder {
	return adminRequest(a, http.MethodPost, fmt.Sprintf("%s/toggle?group=test&upstream=primary&enabled=%t", pauseAPI, enabled), "")
}

func pauseStatus(t *testing.T, a *AdminServer, name string, configured, enabled bool, active string) UpstreamState {
	t.Helper()
	res := adminRequest(a, http.MethodGet, pauseAPI+"/status", "")
	expectCode(t, res, http.StatusOK)
	var body struct {
		Groups []struct {
			Name, Active string
			Upstreams    []struct {
				UpstreamState
				Configured *bool `json:"configured_enabled"`
			}
		}
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, g := range body.Groups {
		if g.Name != "test" {
			continue
		}
		for _, u := range g.Upstreams {
			if u.Name != name {
				continue
			}
			if u.Configured == nil || *u.Configured != configured || u.Enabled != enabled || (u.Status == StatusDisabled) == enabled || g.Active != active {
				t.Fatalf("line %s configured=%v enabled=%t status=%s active=%q; want configured=%t enabled=%t active=%q", name, u.Configured, u.Enabled, u.Status, g.Active, configured, enabled, active)
			}
			return u.UpstreamState
		}
	}
	t.Fatalf("missing line %q", name)
	return UpstreamState{}
}

func pauseGet(client *http.Client, url string) (string, error) {
	res, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err == nil && res.StatusCode != http.StatusOK {
		err = fmt.Errorf("data path returned HTTP %d", res.StatusCode)
	}
	return string(b), err
}

func pauseClient(t *testing.T, m *ConfigManager) (*http.Client, string) {
	t.Helper()
	tr := &http.Transport{Proxy: nil}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Timeout: 3 * time.Second}, "http://" + m.cfg.Group("test").Listen + "/data"
}

func pauseWantData(t *testing.T, client *http.Client, url, want string) {
	t.Helper()
	if got, err := pauseGet(client, url); err != nil || got != want {
		t.Fatalf("data = %q, %v, want %q", got, err, want)
	}
}

func pauseRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPauseSurvivesPublication(t *testing.T) {
	primary, ph := pauseUpstream(t, "primary")
	backup, bh := pauseUpstream(t, "backup")
	m, a := pauseFixture(t, primary, backup, true)
	client, url := pauseClient(t, m)
	pauseWantData(t, client, url, "primary")
	disk := pauseRead(t, m.path)
	expectCode(t, pauseToggle(a, false), http.StatusOK)
	if !bytes.Equal(disk, pauseRead(t, m.path)) {
		t.Fatal("pause wrote configuration")
	}
	if _, err := os.Stat(m.path + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("pause created backup: %v", err)
	}
	for _, tc := range []struct{ name, verb, path, body string }{
		{"read-only", http.MethodGet, "/config", ""},
		{"sort", http.MethodPut, "/ui/order", `{"sort_mode":"recent"}`},
		{"line-order", http.MethodPut, "/groups/test/upstreams/order", `{"order":["backup","primary"]}`},
		{"restore-line-order", http.MethodPut, "/groups/test/upstreams/order", `{"order":["primary","backup"]}`},
		{"settings", http.MethodPut, "/settings", `{"log":{"level":"debug"}}`},
		{"other-comment", http.MethodPut, "/groups", `{"name":"other","comment":"note"}`},
		{"line-comment", http.MethodPut, "/groups/test/upstreams", `{"name":"primary","comment":"note"}`},
		{"same-disk-reload", http.MethodPost, "/reload", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := pauseRead(t, m.path)
			var response *httptest.ResponseRecorder
			if tc.name == "sort" {
				config := adminRequest(a, http.MethodGet, pauseAPI+"/config", "")
				expectCode(t, config, http.StatusOK)
				var current struct{ Revision string }
				if err := json.Unmarshal(config.Body.Bytes(), &current); err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(tc.verb, pauseAPI+tc.path, strings.NewReader(tc.body))
				req.Header.Set("X-Linkgate-Token", a.Token())
				if current.Revision != "" {
					req.Header.Set("If-Match", current.Revision)
				}
				response = httptest.NewRecorder()
				a.Handler().ServeHTTP(response, req)
			} else {
				response = adminRequest(a, tc.verb, pauseAPI+tc.path, tc.body)
			}
			expectCode(t, response, http.StatusOK)
			pauseStatus(t, a, "primary", true, false, "backup")
			pauseWantData(t, client, url, "backup")
			if m.cfg.Group("test").Upstreams == nil || !findUpstream(m.cfg.Group("test"), "primary").IsEnabled() {
				t.Fatal("runtime pause contaminated loaded configuration")
			}
			if tc.verb != http.MethodPut && !bytes.Equal(before, pauseRead(t, m.path)) {
				t.Fatal("read/reload wrote configuration")
			}
		})
	}
	if ph.traffic.Load() != 1 || bh.traffic.Load() != 8 {
		t.Fatalf("forward counts primary/backup=%d/%d, want 1/8", ph.traffic.Load(), bh.traffic.Load())
	}
	expectCode(t, pauseToggle(a, true), http.StatusOK)
	pauseStatus(t, a, "primary", true, true, "primary")
	pauseWantData(t, client, url, "primary")
}

func TestPauseConfiguredDisabledCannotBeRestoredByToggleOrProbe(t *testing.T) {
	primary, ph := pauseUpstream(t, "primary")
	backup, bh := pauseUpstream(t, "backup")
	m, a := pauseFixture(t, primary, backup, false)
	client, url := pauseClient(t, m)
	disk := pauseRead(t, m.path)
	conflict := pauseToggle(a, true)
	expectCode(t, conflict, http.StatusConflict)
	var failure struct{ Code, Error string }
	if err := json.Unmarshal(conflict.Body.Bytes(), &failure); err != nil || failure.Code != "configured_disabled" || !strings.Contains(failure.Error, "编辑") {
		t.Fatalf("missing edit-config guidance: %s", conflict.Body)
	}
	expectCode(t, pauseToggle(a, false), http.StatusOK)
	m.monitor.probeAll(context.Background())
	if ph.probes.Load() != 0 || bh.probes.Load() != 1 {
		t.Fatalf("periodic probe counts primary/backup=%d/%d, want 0/1", ph.probes.Load(), bh.probes.Load())
	}
	manual := adminRequest(a, http.MethodPost, pauseAPI+"/probe?group=test&upstream=primary", "")
	expectCode(t, manual, http.StatusOK)
	var result ProbeResult
	if err := json.Unmarshal(manual.Body.Bytes(), &result); err != nil || !result.OK || ph.probes.Load() != 1 {
		t.Fatalf("manual diagnostic did not reach primary: %s, hits=%d", manual.Body, ph.probes.Load())
	}
	u := pauseStatus(t, a, "primary", false, false, "backup")
	if !u.LastProbeAt.IsZero() || u.Reach || u.ProbeSuccesses != 0 || u.ProbeWindow == nil || u.ProbeWindow.Total != 1 {
		t.Fatalf("manual diagnostic affected live health or lost history: %+v", u)
	}
	pauseWantData(t, client, url, "backup")
	if ph.traffic.Load() != 0 || bh.traffic.Load() != 1 || !bytes.Equal(disk, pauseRead(t, m.path)) {
		t.Fatal("disabled target handled traffic, or toggle/probe changed configuration")
	}
	expectCode(t, adminRequest(a, http.MethodPut, pauseLines, `{"name":"primary","enabled":true}`), http.StatusOK)
	pauseStatus(t, a, "primary", true, true, "primary")
	m.monitor.probeAll(context.Background())
	pauseWantData(t, client, url, "primary")
	if ph.probes.Load() != 2 || ph.traffic.Load() != 1 {
		t.Fatal("explicit config enable did not restore periodic checks and forwarding")
	}
}

func TestPauseDoesNotSurviveIdentityOrLifecycleChanges(t *testing.T) {
	for _, kind := range []string{"url", "rename", "delete-readd", "config-off-on", "restart"} {
		t.Run(kind, func(t *testing.T) {
			primary, _ := pauseUpstream(t, "primary")
			backup, _ := pauseUpstream(t, "backup")
			m, a := pauseFixture(t, primary, backup, true)
			expectCode(t, pauseToggle(a, false), http.StatusOK)
			wantLine, wantData := "primary", "primary"
			switch kind {
			case "url":
				replacement, _ := pauseUpstream(t, "replacement")
				expectCode(t, adminRequest(a, http.MethodPut, pauseLines, fmt.Sprintf(`{"name":"primary","url":%q}`, replacement)), http.StatusOK)
				wantData = "replacement"
			case "rename":
				if err := m.Mutate(func(c *Config) error {
					findUpstream(c.Group("test"), "primary").Name = "renamed"
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				wantLine = "renamed"
			case "delete-readd":
				expectCode(t, adminRequest(a, http.MethodDelete, pauseLines, `{"name":"primary"}`), http.StatusOK)
				expectCode(t, pauseToggle(a, true), http.StatusNotFound)
				expectCode(t, adminRequest(a, http.MethodPost, pauseLines, fmt.Sprintf(`{"name":"primary","url":%q,"priority":10}`, primary)), http.StatusCreated)
			case "config-off-on":
				expectCode(t, adminRequest(a, http.MethodPut, pauseLines, `{"name":"primary","enabled":false}`), http.StatusOK)
				pauseStatus(t, a, "primary", false, false, "backup")
				expectCode(t, pauseToggle(a, true), http.StatusConflict)
				expectCode(t, adminRequest(a, http.MethodPut, pauseLines, `{"name":"primary","enabled":true}`), http.StatusOK)
			case "restart":
				m.Close()
				m, a = pauseStart(t, m.path)
			}
			pauseStatus(t, a, wantLine, true, true, wantLine)
			client, url := pauseClient(t, m)
			pauseWantData(t, client, url, wantData)
		})
	}
}

func TestPauseToggleOptionalRevisionRejectsStaleTarget(t *testing.T) {
	primary, _ := pauseUpstream(t, "primary")
	backup, _ := pauseUpstream(t, "backup")
	replacement, _ := pauseUpstream(t, "replacement")
	m, a := pauseFixture(t, primary, backup, true)
	getRevision := func() string {
		t.Helper()
		res := adminRequest(a, http.MethodGet, pauseAPI+"/config", "")
		expectCode(t, res, http.StatusOK)
		var body struct{ Revision string }
		if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Revision == "" {
			t.Fatalf("missing revision: %v", err)
		}
		return body.Revision
	}
	at := func(revision string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, pauseAPI+"/toggle?group=test&upstream=primary&enabled=true", nil)
		req.Header.Set("X-Linkgate-Token", a.Token())
		req.Header.Set("If-Match", revision)
		res := httptest.NewRecorder()
		a.Handler().ServeHTTP(res, req)
		return res
	}
	old := getRevision()
	expectCode(t, adminRequest(a, http.MethodPut, pauseLines, fmt.Sprintf(`{"name":"primary","url":%q}`, replacement)), http.StatusOK)
	expectCode(t, pauseToggle(a, false), http.StatusOK) // old callers continue to work
	disk, bak := pauseRead(t, m.path), pauseRead(t, m.path+".bak")
	expectCode(t, at(old), http.StatusPreconditionFailed)
	pauseStatus(t, a, "primary", true, false, "backup")
	expectCode(t, at(getRevision()), http.StatusOK)
	pauseStatus(t, a, "primary", true, true, "primary")
	if !bytes.Equal(disk, pauseRead(t, m.path)) || !bytes.Equal(bak, pauseRead(t, m.path+".bak")) {
		t.Fatal("revision-aware toggle wrote configuration or backup")
	}
}

func TestPauseDuringConcurrentPublication(t *testing.T) {
	primary, ph := pauseUpstream(t, "primary")
	backup, bh := pauseUpstream(t, "backup")
	m, a := pauseFixture(t, primary, backup, true)
	client, url := pauseClient(t, m)
	expectCode(t, pauseToggle(a, false), http.StatusOK)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-start
			for range 30 {
				if got, err := pauseGet(client, url); err != nil || got != "backup" {
					t.Errorf("new request reached %q, err=%v, want backup", got, err)
					return
				}
			}
		})
	}
	wg.Go(func() {
		<-start
		for range 30 {
			m.monitor.probeAll(context.Background())
		}
	})
	wg.Go(func() {
		<-start
		for range 30 {
			if res := pauseToggle(a, false); res.Code != http.StatusOK {
				t.Errorf("pause during publication: HTTP %d", res.Code)
				return
			}
		}
	})
	close(start)
	for i := range 20 {
		if res := adminRequest(a, http.MethodPut, pauseAPI+"/groups", fmt.Sprintf(`{"name":"other","comment":"rev-%d"}`, i)); res.Code != http.StatusOK {
			t.Errorf("publication: HTTP %d: %s", res.Code, res.Body)
			break
		}
	}
	wg.Wait()
	if ph.traffic.Load() != 0 || ph.probes.Load() != 0 || bh.traffic.Load() != 120 || bh.probes.Load() == 0 {
		t.Fatalf("primary data/probes=%d/%d, backup data/probes=%d/%d", ph.traffic.Load(), ph.probes.Load(), bh.traffic.Load(), bh.probes.Load())
	}
	pauseStatus(t, a, "primary", true, false, "backup")
}
