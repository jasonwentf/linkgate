package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func terminalOutcomeEvents(events []Event) []Event {
	var out []Event
	for _, event := range events {
		if event.Outcome != "" && event.Kind != "failover" {
			out = append(out, event)
		}
	}
	return out
}

func outcomeStreamEvents(t *testing.T, admin *AdminServer, stream string) ([]Event, string) {
	t.Helper()
	w := adminRequest(admin, http.MethodGet,
		"/__linkgate/v1/events?group=test&limit=100&stream="+stream, "")
	expectCode(t, w, http.StatusOK)
	var body struct{ Events []Event }
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("stream %s events: %v, %s", stream, err, w.Body.String())
	}
	return body.Events, w.Body.String()
}

func waitFinalRouteState(t *testing.T, store *Store, cfg *Config, name string, ready func(UpstreamState) bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if ready(testState(t, store, cfg, name)) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for route %s terminal state", name)
		}
		time.Sleep(time.Millisecond)
	}
}

func waitFinalHandler(t *testing.T, done <-chan any) any {
	t.Helper()
	select {
	case value := <-done:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for request handler")
		return nil
	}
}

func readOutcomePayload(t *testing.T, r *http.Request) bool {
	t.Helper()
	data, err := io.ReadAll(r.Body)
	if err != nil || string(data) != outcomePayload || r.Method != http.MethodPost ||
		r.URL.Path != "/outcome-private/route" || r.URL.RawQuery != outcomeQuery {
		t.Errorf("upstream did not receive the original POST: %v", err)
		return false
	}
	return true
}

// The terminal success is committed before the event is emitted. Cancellation
// while the handler is finishing must not add a second cancel event or replace
// the success counters with a cancel-only count.
func TestOutcomeFinalSuccessThenCancel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !readOutcomePayload(t, r) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "complete")
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL, Priority: intPtr(10)})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Hold the event ring so the terminal event is emitted after cancellation.
	events.mu.Lock()
	unlocked := false
	unlockEvents := func() {
		if !unlocked {
			unlocked = true
			events.mu.Unlock()
		}
	}
	defer unlockEvents()

	request := newOutcomeRequest(t, ctx, "http://synthetic.invalid", outcomePayload)
	recorder := httptest.NewRecorder()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		engine.Handler("test").ServeHTTP(recorder, request)
	}()
	waitFinalRouteState(t, store, cfg, "primary", func(s UpstreamState) bool { return s.RequestsOK >= 1 })
	cancel()
	unlockEvents()
	if value := waitFinalHandler(t, done); value != nil {
		t.Fatalf("unexpected handler panic: %v", value)
	}
	if ctx.Err() == nil {
		t.Fatal("test did not cancel the request context")
	}
	if recorder.Code != http.StatusOK || recorder.Body.String() != "complete" {
		t.Fatalf("client response = %d %q", recorder.Code, recorder.Body.String())
	}

	stats, statsJSON := outcomeStats(t, admin)
	if stats.Total != 1 || stats.Success != 1 || stats.Failed != 0 || stats.Canceled != 0 || len(stats.UALines) != 1 {
		t.Fatalf("late cancel replaced success stats: %+v", stats)
	}
	row := stats.UALines[0]
	if row.Line != "primary" || row.UA != "curl" || row.Count != 1 || row.Failed != 0 ||
		row.Outcomes != (requestOutcomeCounts{ResponseReceived: 1}) {
		t.Fatalf("late cancel success row = %+v", row)
	}
	all, eventsJSON := outcomeEvents(t, admin)
	terminal := terminalOutcomeEvents(all)
	if len(terminal) != 1 || terminal[0].Outcome != outcomeResponseReceived || terminal[0].Status != http.StatusOK || terminal[0].Kind != "request" {
		t.Fatalf("terminal events after late cancel = %+v", terminal)
	}
	for _, event := range all {
		if event.Outcome == outcomeClientCanceled {
			t.Fatalf("late cancel emitted a second cancel event: %+v", all)
		}
	}
	assertOutcomePrivate(t, statsJSON, eventsJSON)
}

// Truncation records its terminal failure before panic handling unwinds. A
// cancellation arriving during that cleanup must keep the interrupted failure.
func TestOutcomeFinalTruncatedThenCancel(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !readOutcomePayload(t, r) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Length", "100")
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "partial")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("upstream flush: %v", err)
		}
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL, Priority: intPtr(10)})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	events.mu.Lock()
	unlocked := false
	unlockEvents := func() {
		if !unlocked {
			unlocked = true
			events.mu.Unlock()
		}
	}
	defer unlockEvents()

	request := newOutcomeRequest(t, ctx, "http://synthetic.invalid", outcomePayload)
	recorder := httptest.NewRecorder()
	done := make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		engine.Handler("test").ServeHTTP(recorder, request)
	}()
	waitFinalRouteState(t, store, cfg, "primary", func(s UpstreamState) bool { return s.RequestsFailed >= 1 })
	cancel()
	unlockEvents()
	if value := waitFinalHandler(t, done); value != http.ErrAbortHandler {
		t.Fatalf("handler panic = %v, want http.ErrAbortHandler", value)
	}
	if ctx.Err() == nil {
		t.Fatal("test did not cancel the request context after truncation")
	}

	stats, statsJSON := outcomeStats(t, admin)
	if stats.Total != 1 || stats.Success != 0 || stats.Failed != 1 || stats.Canceled != 0 || len(stats.UALines) != 1 {
		t.Fatalf("late cancel replaced truncation stats: %+v", stats)
	}
	row := stats.UALines[0]
	if row.Line != "primary" || row.UA != "curl" || row.Count != 1 || row.Failed != 1 ||
		row.Outcomes != (requestOutcomeCounts{ResponseInterrupted: 1}) {
		t.Fatalf("truncation row = %+v", row)
	}
	all, eventsJSON := outcomeEvents(t, admin)
	terminal := terminalOutcomeEvents(all)
	if len(terminal) != 1 || terminal[0].Outcome != outcomeResponseInterrupted || terminal[0].Status != http.StatusOK || terminal[0].Kind != "request" {
		t.Fatalf("terminal events after truncated cancel = %+v", terminal)
	}
	for _, event := range all {
		if event.Outcome == outcomeClientCanceled {
			t.Fatalf("truncated cancel emitted a cancel event: %+v", all)
		}
	}
	assertOutcomePrivate(t, statsJSON, eventsJSON)
}

type cancelOn502Writer struct {
	header        http.Header
	status        int
	body          bytes.Buffer
	cancel        context.CancelFunc
	once          sync.Once
	canceledWrite bool
}

func (w *cancelOn502Writer) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *cancelOn502Writer) WriteHeader(status int) {
	if w.status != 0 {
		return
	}
	w.status = status
	if status == http.StatusBadGateway && w.cancel != nil {
		w.once.Do(func() {
			w.canceledWrite = true
			w.cancel()
		})
	}
}

func (w *cancelOn502Writer) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	return w.body.Write(p)
}

// A 502 writeback can observe client cancellation after the result-unknown
// failure was already recorded. It must stay one failure, not become canceled.
func TestOutcomeFinal502WritebackCancel(t *testing.T) {
	var primaryHits, primaryReads, backupHits atomic.Int32
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if !readOutcomePayload(t, r) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		primaryReads.Add(1)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Errorf("hijack: %v", err)
			return
		}
		_ = conn.Close()
	}))
	defer primary.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer backup.Close()
	cfg := testConfig(
		UpstreamConfig{Name: "primary", URL: primary.URL, Priority: intPtr(10)},
		UpstreamConfig{Name: "backup", URL: backup.URL, Priority: intPtr(20)},
	)
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	request := newOutcomeRequest(t, ctx, "http://synthetic.invalid", outcomePayload)
	writer := &cancelOn502Writer{cancel: cancel}
	engine.Handler("test").ServeHTTP(writer, request)
	if !writer.canceledWrite || ctx.Err() == nil {
		t.Fatal("test did not cancel during 502 writeback")
	}
	if writer.status != http.StatusBadGateway {
		t.Fatalf("client status = %d, want 502", writer.status)
	}
	var observation struct {
		Error struct {
			Type     string
			Group    string
			Upstream string
			Outcome  RequestOutcome
		}
	}
	if err := json.Unmarshal(writer.body.Bytes(), &observation); err != nil {
		t.Fatalf("502 body: %v, %s", err, writer.body.String())
	}
	if observation.Error.Type != "linkgate_upstream_result_unknown" || observation.Error.Outcome != outcomeResultUnknown ||
		observation.Error.Group != "test" || observation.Error.Upstream != "primary" {
		t.Fatalf("502 observation = %+v", observation.Error)
	}
	if primaryHits.Load() != 1 || primaryReads.Load() != 1 || backupHits.Load() != 0 {
		t.Fatalf("attempt counters primary=%d/%d backup=%d", primaryHits.Load(), primaryReads.Load(), backupHits.Load())
	}

	stats, statsJSON := outcomeStats(t, admin)
	if stats.Total != 1 || stats.Success != 0 || stats.Failed != 1 || stats.Canceled != 0 || stats.Failover != 0 || len(stats.UALines) != 1 {
		t.Fatalf("502 cancel replaced failure stats: %+v", stats)
	}
	row := stats.UALines[0]
	if row.Line != "" || row.UA != "curl" || row.Count != 1 || row.Failed != 1 ||
		row.Outcomes != (requestOutcomeCounts{ResultUnknown: 1}) {
		t.Fatalf("502 failure row = %+v", row)
	}
	all, eventsJSON := outcomeEvents(t, admin)
	terminal := terminalOutcomeEvents(all)
	if len(terminal) != 1 || terminal[0].Outcome != outcomeResultUnknown || terminal[0].Kind != "request" {
		t.Fatalf("terminal events after 502 cancel = %+v", terminal)
	}
	for _, event := range all {
		if event.Outcome == outcomeClientCanceled {
			t.Fatalf("502 writeback cancel emitted a cancel event: %+v", all)
		}
	}
	state := testState(t, store, cfg, "primary")
	if state.RequestsFailed == 0 {
		t.Fatal("502 route failure was not recorded")
	}
	assertOutcomePrivate(t, writer.body.String(), statsJSON, eventsJSON)
}

// A configured 524 keeps its health terminal in the state ring only; the
// request ring must not receive a duplicate health/request entry.
func TestOutcome524HealthTerminalStaysInStateRing(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !readOutcomePayload(t, r) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(524)
		_, _ = io.WriteString(w, "upstream error")
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL, Priority: intPtr(10), FailureStatuses: []int{524}})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())

	request := newOutcomeRequest(t, t.Context(), "http://synthetic.invalid", outcomePayload)
	recorder := httptest.NewRecorder()
	engine.Handler("test").ServeHTTP(recorder, request)
	if recorder.Code != 524 || recorder.Body.String() != "upstream error" {
		t.Fatalf("524 response = %d %q", recorder.Code, recorder.Body.String())
	}

	stats, statsJSON := outcomeStats(t, admin)
	if stats.Total != 1 || stats.Success != 0 || stats.Failed != 1 || stats.Canceled != 0 || len(stats.UALines) != 1 {
		t.Fatalf("524 stats = %+v", stats)
	}
	row := stats.UALines[0]
	if row.Line != "primary" || row.Count != 1 || row.Failed != 1 ||
		row.Outcomes != (requestOutcomeCounts{ResponseReceived: 1}) {
		t.Fatalf("524 row = %+v", row)
	}
	all, eventsJSON := outcomeEvents(t, admin)
	terminal := terminalOutcomeEvents(all)
	if len(terminal) != 1 || terminal[0].Kind != "health" || terminal[0].Outcome != outcomeResponseReceived || terminal[0].Status != 524 {
		t.Fatalf("524 combined terminal events = %+v", terminal)
	}
	stateEvents, stateJSON := outcomeStreamEvents(t, admin, "state")
	if len(stateEvents) != 1 || stateEvents[0].Kind != "health" || stateEvents[0].Outcome != outcomeResponseReceived ||
		stateEvents[0].Status != 524 || stateEvents[0].Upstream != "primary" {
		t.Fatalf("524 state ring events = %+v", stateEvents)
	}
	requestEvents, requestJSON := outcomeStreamEvents(t, admin, "request")
	if len(requestEvents) != 0 {
		t.Fatalf("524 leaked into request ring: %+v", requestEvents)
	}
	rings := events.RingStats()
	stateStats, okState := rings["state"].(map[string]int)
	requestStats, okRequest := rings["request"].(map[string]int)
	if !okState || !okRequest || stateStats["count"] != 1 || requestStats["count"] != 0 {
		t.Fatalf("524 ring counts = %+v", rings)
	}
	if state := testState(t, store, cfg, "primary"); state.RequestsFailed != 1 {
		t.Fatalf("524 route failure = %+v", state)
	}
	assertOutcomePrivate(t, statsJSON, eventsJSON, stateJSON, requestJSON, recorder.Body.String())
}

// A request that enters already canceled with no eligible line stays a
// cancellation, not a local rejection or a request-bucket failure.
func TestOutcomeFinalEarlyCancelNoEligibleLine(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://127.0.0.1:1", Priority: intPtr(10)})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	store.SetEnabled("test", "primary", false)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	engine.Handler("test").ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/canceled", nil).WithContext(ctx))

	stats, statsJSON := outcomeStats(t, admin)
	if stats.Total != 1 || stats.Canceled != 1 || stats.Failed != 0 || stats.Success != 0 || len(stats.UALines) != 0 {
		t.Fatalf("early cancel no-eligible stats = %+v", stats)
	}
	all, eventsJSON := outcomeEvents(t, admin)
	if len(all) != 1 || all[0].Outcome != outcomeClientCanceled || all[0].Kind != "request" {
		t.Fatalf("early cancel no-eligible events = %+v", all)
	}
	if state := testState(t, store, cfg, "primary"); state.RequestsFailed != 0 {
		t.Fatalf("early cancel no-eligible route failure = %+v", state)
	}
	assertOutcomePrivate(t, statsJSON, eventsJSON)
}
