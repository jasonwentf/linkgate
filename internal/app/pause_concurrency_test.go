package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPauseResumedHealthIgnoresEarlierSelectedRequests(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		status               int
		closeWithoutResponse bool
	}{
		{"successful-stream", http.StatusOK, false},
		{"route-failure-response", 524, false},
		{"no-response", http.StatusBadGateway, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arrived, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if tc.closeWithoutResponse {
					_, _ = io.Copy(io.Discard, r.Body)
					close(arrived)
					<-release
					conn, _, err := w.(http.Hijacker).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					_ = conn.Close()
					return
				}
				w.WriteHeader(tc.status)
				w.(http.Flusher).Flush()
				close(arrived)
				<-release
				_, _ = io.WriteString(w, "primary")
			}))
			t.Cleanup(up.Close)
			defer unblock()
			backup, bh := pauseUpstream(t, "backup")
			m, a := pauseFixture(t, up.URL, backup, true)
			if err := m.Mutate(func(c *Config) error {
				c.Health.FailThreshold = 1
				c.Groups[0].Upstreams[0].FailureStatuses = []int{524}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			client, url := pauseClient(t, m)
			var got int
			var requestErr error
			go func() {
				defer close(done)
				resp, err := client.Post(url, "text/plain", strings.NewReader("synthetic"))
				if err != nil {
					requestErr = err
					return
				}
				defer resp.Body.Close()
				got = resp.StatusCode
				_, requestErr = io.Copy(io.Discard, resp.Body)
			}()
			waitSignal(t, arrived)
			expectCode(t, pauseToggle(a, false), http.StatusOK)
			pauseStatus(t, a, "primary", true, false, "backup")
			expectCode(t, pauseToggle(a, true), http.StatusOK)
			unblock()
			waitSignal(t, done)
			if got != tc.status || requestErr != nil || hits.Load() != 1 || bh.traffic.Load() != 0 {
				t.Fatalf("HTTP=%d err=%v primary/backup=%d/%d; want HTTP=%d and 1/0", got, requestErr, hits.Load(), bh.traffic.Load(), tc.status)
			}
			u := pauseStatus(t, a, "primary", true, true, "primary")
			if u.Status != StatusUnknown || !u.LastQualifiedSuccessAt.IsZero() || u.LastRequestErrorCurrent || u.ConsecutiveFailures != 0 || u.ConsecutiveSuccesses != 0 {
				t.Fatalf("earlier attempt updated resumed health: %+v", u)
			}
			if u.RequestTotal() != 1 || (u.RequestsOK == 1) != (tc.status == http.StatusOK) || u.LastRequestAt.IsZero() {
				t.Fatalf("earlier attempt missing or duplicated in business counters: %+v", u)
			}
		})
	}
}

func TestPauseGroupEligibilityIsOneSnapshot(t *testing.T) {
	primary, _ := pauseUpstream(t, "primary")
	backup, _ := pauseUpstream(t, "backup")
	m, a := pauseFixture(t, primary, backup, true)
	g := m.engine.group("test")
	expectCode(t, adminRequest(a, http.MethodPost, pauseAPI+"/toggle?group=test&upstream=backup&enabled=false", ""), http.StatusOK)
	stop := make(chan struct{})
	var writes sync.WaitGroup
	writes.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			// One Store transaction: no reader can legitimately see both or neither.
			m.store.mu.Lock()
			p, b := m.store.get("test", "primary"), m.store.get("test", "backup")
			p.Enabled, b.Enabled = b.Enabled, p.Enabled
			m.store.mu.Unlock()
		}
	})
	defer func() { close(stop); writes.Wait() }()
	for range 2000 {
		frozen := m.engine.freezeLines(g)
		if frozen["primary"].enabled == frozen["backup"].enabled {
			t.Fatal("entry freeze mixed eligibility from separate snapshots")
		}
		order, live := m.engine.selectCandidates(g, frozen, 0, "")
		if len(order) != 1 || !live[order[0].cfg.Name].enabled {
			t.Fatal("candidate selection mixed eligibility from separate snapshots")
		}
	}
}

func TestPauseResumeClearsProbeThresholdCounts(t *testing.T) {
	primary, _ := pauseUpstream(t, "primary")
	backup, _ := pauseUpstream(t, "backup")
	m, a := pauseFixture(t, primary, backup, true)
	limit := m.store.Thresholds().FailThreshold
	for range limit - 1 {
		m.store.RecordProbe("test", "primary", false, time.Millisecond, "synthetic failure")
	}
	expectCode(t, pauseToggle(a, false), http.StatusOK)
	expectCode(t, pauseToggle(a, true), http.StatusOK)
	m.store.RecordProbe("test", "primary", false, time.Millisecond, "first failure after resume")
	u := pauseStatus(t, a, "primary", true, true, "primary")
	if limit < 2 || u.Status != StatusUnknown || u.ProbeFailures != 1 {
		t.Fatalf("first failure reused pre-pause threshold counts: threshold=%d line=%+v", limit, u)
	}
}

func TestPauseRejectsStaleProbeCallbacks(t *testing.T) {
	for _, tc := range []struct {
		name, method string
		manual       bool
	}{
		{"periodic-reload", "reload", false},
		{"manual-reload", "reload", true},
		{"periodic-pause-resume", "pause-resume", false},
		{"manual-started-paused", "start-paused", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arrived, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			var hits atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if hits.Add(1) == 1 {
					close(arrived)
					<-release
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			t.Cleanup(up.Close)
			defer unblock()
			backup, _ := pauseUpstream(t, "backup")
			m, a := pauseFixture(t, up.URL, backup, true)
			old, line := m.cfg, m.cfg.Groups[0].Upstreams[0]
			if tc.method == "start-paused" {
				expectCode(t, pauseToggle(a, false), http.StatusOK)
			}
			go func() {
				defer close(done)
				m.monitor.probeOne(context.Background(), old, "test", line, tc.manual)
			}()
			waitSignal(t, arrived)
			switch tc.method {
			case "reload":
				expectCode(t, pauseToggle(a, false), http.StatusOK)
				expectCode(t, adminRequest(a, http.MethodPost, pauseAPI+"/reload", ""), http.StatusOK)
				// A dispatched cycle using an obsolete snapshot must not start a probe.
				m.monitor.probeOne(context.Background(), old, "test", line, false)
			case "pause-resume":
				expectCode(t, pauseToggle(a, false), http.StatusOK)
				// A queued worker must recheck after the scheduler's earlier scan.
				m.monitor.probeOne(context.Background(), old, "test", line, false)
				expectCode(t, pauseToggle(a, true), http.StatusOK)
			case "start-paused":
				expectCode(t, pauseToggle(a, true), http.StatusOK)
			}
			unblock()
			waitSignal(t, done)
			wantHistory := 0
			if tc.method == "start-paused" {
				wantHistory = 1
			}
			u := pauseStatus(t, a, "primary", true, tc.method != "reload", map[bool]string{true: "backup", false: "primary"}[tc.method == "reload"])
			if hits.Load() != 1 || !u.LastProbeAt.IsZero() || u.Reach || u.ProbeWindow == nil || u.ProbeWindow.Total != wantHistory {
				t.Fatalf("stale/skipped probe leaked into health: hits=%d line=%+v, want history=%d", hits.Load(), u, wantHistory)
			}
		})
	}
}

func TestPauseKeepsFrozenInFlightEligibilityAcrossPublication(t *testing.T) {
	primary, ph := pauseUpstream(t, "primary")
	backup, bh := pauseUpstream(t, "backup")
	m, a := pauseFixture(t, primary, backup, true)
	client, url := pauseClient(t, m)
	h := m.engine.Handler("test")
	reader, writer := io.Pipe()
	defer writer.Close()
	res := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(res, httptest.NewRequest(http.MethodPost, url, reader))
	}()
	// Reading the first body byte means entry eligibility has already frozen.
	if _, err := writer.Write([]byte("{")); err != nil {
		t.Fatal(err)
	}
	expectCode(t, pauseToggle(a, false), http.StatusOK)
	expectCode(t, adminRequest(a, http.MethodPost, pauseAPI+"/reload", ""), http.StatusOK)
	pauseWantData(t, client, url, "backup")
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	waitSignal(t, done)
	if res.Code != http.StatusOK || res.Body.String() != "primary" || ph.traffic.Load() != 1 || bh.traffic.Load() != 1 {
		t.Fatalf("frozen request: HTTP %d %q, hits primary/backup=%d/%d", res.Code, res.Body, ph.traffic.Load(), bh.traffic.Load())
	}
	u := pauseStatus(t, a, "primary", true, false, "backup")
	if u.RequestsOK != 0 || u.RequestsFailed != 0 {
		t.Fatalf("old request mutated published state: %+v", u)
	}
}
