package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestQualifiedSuccessEvidenceStatusMatrix(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		failure   failureStatuses
		qualified bool
	}{
		{name: "complete 200", status: http.StatusOK, qualified: true},
		{name: "complete 302", status: http.StatusFound, qualified: true},
		{name: "401 is not qualified", status: http.StatusUnauthorized},
		{name: "503 is not qualified", status: http.StatusServiceUnavailable},
		{name: "configured 524 fault is not qualified", status: 524, failure: failureStatuses{524}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "complete response")
			}))
			defer upstream.Close()
			cfg := testConfig(UpstreamConfig{Name: "line", URL: upstream.URL, FailureStatuses: tc.failure})
			engine, store, _ := testEngine(t, cfg)
			response := httptest.NewRecorder()
			engine.Handler("test").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/", nil))
			if response.Code != tc.status {
				t.Fatalf("proxy status = %d, want %d", response.Code, tc.status)
			}
			state := testState(t, store, cfg, "line")
			if got := !state.LastQualifiedSuccessAt.IsZero(); got != tc.qualified {
				t.Fatalf("qualified evidence present = %v, want %v (state %+v)", got, tc.qualified, state)
			}
			if tc.status == http.StatusUnauthorized && state.LastSuccessAt.IsZero() {
				t.Fatal("ordinary 401 LastSuccessAt semantics unexpectedly changed")
			}
		})
	}
}

type errorAfterPayloadReader struct{ sent bool }

func (r *errorAfterPayloadReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "data: partial\n\n"), nil
	}
	return 0, errors.New("truncated SSE stream")
}

type cancelAfterPayloadReader struct {
	ctx     context.Context
	entered chan struct{}
	sent    bool
}

func (r *cancelAfterPayloadReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		return copy(p, "data: partial\n\n"), nil
	}
	close(r.entered)
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func TestIncompleteAndCanceledStreamsDoNotQualify(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cancel    bool
		wantPanic bool
	}{
		{name: "truncated SSE", wantPanic: true},
		{name: "client canceled", cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(UpstreamConfig{Name: "line", URL: "http://line.invalid"})
			engine, store, _ := testEngine(t, cfg)
			g := engine.group("test")
			up := g.upstreams[0]
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			request := httptest.NewRequest(http.MethodGet, "/events", nil).WithContext(ctx)
			reader := io.Reader(&errorAfterPayloadReader{})
			var entered chan struct{}
			if tc.cancel {
				entered = make(chan struct{})
				reader = &cancelAfterPayloadReader{ctx: ctx, entered: entered}
			}
			response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(reader), ContentLength: -1}
			writer := httptest.NewRecorder()
			done := make(chan bool, 1)
			go func() {
				panicked := false
				defer func() {
					if recovered := recover(); recovered != nil {
						panicked = true
						if recovered != http.ErrAbortHandler {
							t.Errorf("unexpected stream panic: %v", recovered)
						}
					}
					done <- panicked
				}()
				engine.stream(writer, request, response, g, up, "line", 0, time.Now())
			}()
			if tc.cancel {
				select {
				case <-entered:
					cancel()
				case <-time.After(time.Second):
					t.Fatal("stream did not wait for the next event")
				}
			}
			panicked := <-done
			if panicked != tc.wantPanic {
				t.Fatalf("stream panic = %v, want %v", panicked, tc.wantPanic)
			}
			if state := testState(t, store, cfg, "line"); !state.LastQualifiedSuccessAt.IsZero() {
				t.Fatalf("incomplete stream recorded qualified success: %+v", state)
			}
		})
	}
}

func TestPeriodicSuppressionSkipsHistoryButManualProbeStillRuns(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	cfg := testConfig(UpstreamConfig{Name: "line", URL: upstream.URL})
	cfg.Health.Enabled = true
	cfg.Health.SuppressOnRecentSuccess = true
	cfg.Health.Interval = Duration{15 * time.Second}
	_, store, events := testEngine(t, cfg)
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	store.RecordProbeResult("test", "line", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	store.RecordQualifiedSuccess(cfg, "test", "line")
	before := testState(t, store, cfg, "line")
	probesBefore, _ := store.queryProbes("test", "line", time.Time{}, nil, 10)

	monitor.probeAll(context.Background())
	if hits.Load() != 0 {
		t.Fatalf("periodic probes made %d requests despite suppression", hits.Load())
	}
	after := testState(t, store, cfg, "line")
	probesAfter, _ := store.queryProbes("test", "line", time.Time{}, nil, 10)
	if !after.LastProbeAt.Equal(before.LastProbeAt) || after.ProbeSuccesses != before.ProbeSuccesses || len(probesAfter.Probes) != len(probesBefore.Probes) {
		t.Fatalf("suppressed probe changed state or history: before=%+v after=%+v history=%d/%d", before, after, len(probesBefore.Probes), len(probesAfter.Probes))
	}

	result := monitor.ProbeNowResult("test", "line")
	if !result.OK || hits.Load() != 1 {
		t.Fatalf("manual probe was suppressed: result=%+v requests=%d", result, hits.Load())
	}
}

func TestSuppressionTriStateResolvesPriorityInScheduler(t *testing.T) {
	for _, tc := range []struct {
		name        string
		global      bool
		globalProbe *bool
		line        *bool
		wantHits    int32
	}{
		{name: "global probe true overrides top-level false", global: false, globalProbe: boolPtr(true)},
		{name: "global probe false overrides top-level true", global: true, globalProbe: boolPtr(false), wantHits: 1},
		{name: "line false overrides global probe true", global: false, globalProbe: boolPtr(true), line: boolPtr(false), wantHits: 1},
		{name: "line true overrides global probe false", global: false, globalProbe: boolPtr(false), line: boolPtr(true)},
		{name: "line false overrides top-level true", global: true, line: boolPtr(false), wantHits: 1},
		{name: "line true overrides top-level false", global: false, line: boolPtr(true)},
		{name: "nil global probe inherits top-level true", global: true},
		{name: "nil global probe inherits top-level false", global: false, globalProbe: nil, wantHits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = io.WriteString(w, "ok")
			}))
			defer upstream.Close()
			up := UpstreamConfig{Name: "line", URL: upstream.URL, Probe: ProbeConfig{SuppressOnRecentSuccess: tc.line}}
			cfg := testConfig(up)
			cfg.Health.Enabled = true
			cfg.Health.Interval = Duration{15 * time.Second}
			cfg.Health.SuppressOnRecentSuccess = tc.global
			cfg.Health.Probe.SuppressOnRecentSuccess = tc.globalProbe
			_, store, events := testEngine(t, cfg)
			monitor := NewHealthMonitor(cfg, store, events, testLogger())
			store.RecordProbeResult("test", "line", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
			store.RecordQualifiedSuccess(cfg, "test", "line")

			monitor.probeAll(context.Background())
			if got := hits.Load(); got != tc.wantHits {
				t.Fatalf("scheduled probe requests = %d, want %d", got, tc.wantHits)
			}
		})
	}
}

func TestGlobalProbeSuppressionHotReloadResumesScheduledProbes(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	cfg := testConfig(UpstreamConfig{Name: "line", URL: upstream.URL})
	cfg.Health.Enabled = true
	cfg.Health.Interval = Duration{15 * time.Second}
	cfg.Health.SuppressOnRecentSuccess = false
	cfg.Health.Probe.SuppressOnRecentSuccess = boolPtr(true)
	_, store, events := testEngine(t, cfg)
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	store.RecordProbeResult("test", "line", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	store.RecordQualifiedSuccess(cfg, "test", "line")
	monitor.probeAll(context.Background())
	if hits.Load() != 0 {
		t.Fatalf("enabled global probe suppression did not skip the scheduled probe; hits=%d", hits.Load())
	}

	clone := func(source *Config) *Config {
		next := *source
		next.Groups = append([]GroupConfig(nil), source.Groups...)
		next.Groups[0].Upstreams = append([]UpstreamConfig(nil), source.Groups[0].Upstreams...)
		return &next
	}
	off := clone(cfg)
	off.Health.Probe.SuppressOnRecentSuccess = boolPtr(false)
	store.Load(off, Thresholds{FailThreshold: off.Health.FailThreshold, RecoverThreshold: off.Health.RecoverThreshold}, store)
	monitor.Update(off)
	monitor.probeAll(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("disabled global probe suppression did not probe the next scheduler round; hits=%d", hits.Load())
	}

	on := clone(off)
	on.Health.Probe.SuppressOnRecentSuccess = boolPtr(true)
	store.Load(on, Thresholds{FailThreshold: on.Health.FailThreshold, RecoverThreshold: on.Health.RecoverThreshold}, store)
	monitor.Update(on)
	monitor.probeAll(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("re-enabled global probe suppression did not skip the next scheduler round; hits=%d", hits.Load())
	}
}

func TestSuppressionSwitchHotReloadAppliesToNextSchedulerRound(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, "ok")
	}))
	defer upstream.Close()
	cfg := testConfig(UpstreamConfig{Name: "line", URL: upstream.URL})
	cfg.Health.Enabled = true
	cfg.Health.SuppressOnRecentSuccess = true
	_, store, events := testEngine(t, cfg)
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	store.RecordProbeResult("test", "line", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	store.RecordQualifiedSuccess(cfg, "test", "line")

	monitor.probeAll(context.Background())
	if hits.Load() != 0 {
		t.Fatal("initial enabled suppression did not skip the scheduled probe")
	}
	next := *cfg
	next.Groups = append([]GroupConfig(nil), cfg.Groups...)
	next.Groups[0].Upstreams = append([]UpstreamConfig(nil), cfg.Groups[0].Upstreams...)
	next.Health.SuppressOnRecentSuccess = false
	store.Load(&next, Thresholds{FailThreshold: next.Health.FailThreshold, RecoverThreshold: next.Health.RecoverThreshold}, store)
	monitor.Update(&next)
	monitor.probeAll(context.Background())
	if hits.Load() != 1 {
		t.Fatalf("disabled hot-reloaded suppression did not probe next scheduler round; hits=%d", hits.Load())
	}
}
