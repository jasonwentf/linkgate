package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHealthMonitorProbeThresholdsAndOverrides(t *testing.T) {
	var responseStatus atomic.Int32
	responseStatus.Store(http.StatusNotFound)
	type request struct{ method, path, host, accessID string }
	requests := make(chan request, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- request{r.Method, r.URL.Path, r.Host, r.Header.Get("CF-Access-Client-Id")}
		w.WriteHeader(int(responseStatus.Load()))
	}))
	defer upstream.Close()
	cfg := testConfig(UpstreamConfig{
		Name: "primary", URL: upstream.URL, Host: "probe.example", HealthPath: "/ready",
		Headers: map[string]string{"CF-Access-Client-Id": "test-probe-id"},
	})
	cfg.Health.ProbeMethod = http.MethodHead
	cfg.Health.FailThreshold = 3
	cfg.Health.RecoverThreshold = 2
	_, store, events := testEngine(t, cfg)
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	probe := func(wantOK bool, wantStatus HealthStatus) {
		t.Helper()
		ok, _, msg := monitor.ProbeNow("test", "primary")
		if ok != wantOK {
			t.Fatalf("probe ok = %v, want %v (message %q)", ok, wantOK, msg)
		}
		if status := store.Status("test", "primary"); status != wantStatus {
			t.Fatalf("probe state = %s, want %s", status, wantStatus)
		}
		got := <-requests
		if got.method != http.MethodHead || got.path != "/ready" || got.host != "probe.example" || got.accessID != "test-probe-id" {
			t.Errorf("probe request = %+v", got)
		}
	}
	probe(false, StatusUnknown)
	probe(false, StatusUnknown)
	probe(false, StatusUnhealthy)
	responseStatus.Store(http.StatusNoContent)
	probe(true, StatusUnhealthy)
	probe(true, StatusHealthy)
	state := testState(t, store, cfg, "primary")
	if state.RequestTotal() != 0 || state.LastProbeAt.IsZero() || state.LastProbeError != "" || state.ProbeSuccesses != 2 || state.ConsecutiveFailures != 0 {
		t.Errorf("probe state = %+v", state)
	}
	healthEvents := 0
	for _, event := range events.Recent(0) {
		if event.Kind == "health" {
			healthEvents++
		}
	}
	if healthEvents != 2 {
		t.Errorf("health transition events = %d, want 2", healthEvents)
	}
}

func TestManualProbeEventsUseStateRing(t *testing.T) {
	var status atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	admin.SetProber(monitor)
	for _, code := range []int{204, 503, 503} {
		status.Store(int32(code))
		w := adminRequest(admin, http.MethodPost, "/__linkgate/v1/probe?group=test&upstream=primary", "")
		expectCode(t, w, http.StatusOK)
		var result ProbeResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		stateEvents, _ := events.QueryStream("test", "state", "probe", 0, 100)
		if len(stateEvents) == 0 {
			t.Fatal("manual probe missing from state ring")
		}
		event := stateEvents[len(stateEvents)-1]
		wantLevel := "info"
		if !result.OK {
			wantLevel = "warn"
		}
		if event.Level != wantLevel || event.Group != "test" || event.Upstream != "primary" || event.Status != result.HTTPStatus || event.DurationMS != result.LatencyMS {
			t.Fatalf("event does not match manual result: %+v / %+v", event, result)
		}
		if !strings.Contains(event.Message, "手动") || !strings.Contains(event.Message, result.Class) || (!result.OK && !strings.Contains(event.Message, result.Error)) {
			t.Fatalf("missing source or result summary: %+v", event)
		}
	}
	// Background failure below/at a threshold and repeated failures never add
	// probe events, and request traffic cannot evict the manual audit trail.
	monitor.probeOne(context.Background(), cfg, "test", cfg.Groups[0].Upstreams[0], false)
	for i := 0; i < 150; i++ {
		events.Add(Event{Kind: "request", Level: "warn", Group: "test", Message: "request failed"})
	}
	stateEvents, _ := events.QueryStream("test", "state", "probe", 0, 100)
	if len(stateEvents) != 3 {
		t.Fatalf("manual probe events = %d, want 3", len(stateEvents))
	}
	requestEvents, _ := events.QueryStream("test", "request", "probe", 0, 100)
	if len(requestEvents) != 0 {
		t.Fatalf("manual probes leaked into request ring: %+v", requestEvents)
	}
	expectCode(t, adminRequest(admin, http.MethodPost, "/__linkgate/v1/probe?group=test&upstream=missing", ""), http.StatusNotFound)
	stateEvents, _ = events.QueryStream("test", "state", "probe", 0, 100)
	if len(stateEvents) != 3 {
		t.Fatal("invalid route emitted a probe result")
	}
}
