package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	outcomePath    = "/outcome-private%2Froute"
	outcomeQuery   = "q=outcome-private-query"
	outcomeUA      = "curl/0 outcome-private-UA"
	outcomePayload = "outcome-private-body"
)

func newOutcomeRequest(t *testing.T, ctx context.Context, url, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+outcomePath+"?"+outcomeQuery, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("User-Agent", outcomeUA)
	req.Header.Set("Authorization", "Bearer outcome-private-auth")
	return req
}

func outcomeStats(t *testing.T, admin *AdminServer) (ServiceStats, string) {
	t.Helper()
	w := adminRequest(admin, http.MethodGet, "/__linkgate/v1/stats", "")
	expectCode(t, w, http.StatusOK)
	var stats struct{ Groups []ServiceStats }
	if err := json.Unmarshal(w.Body.Bytes(), &stats); err != nil || len(stats.Groups) != 1 {
		t.Fatalf("stats: %v, %s", err, w.Body.String())
	}
	return stats.Groups[0], w.Body.String()
}

func outcomeEvents(t *testing.T, admin *AdminServer) ([]Event, string) {
	t.Helper()
	w := adminRequest(admin, http.MethodGet, "/__linkgate/v1/events?group=test", "")
	expectCode(t, w, http.StatusOK)
	var events struct{ Events []Event }
	if err := json.Unmarshal(w.Body.Bytes(), &events); err != nil || len(events.Events) == 0 {
		t.Fatalf("events: %v, %s", err, w.Body.String())
	}
	return events.Events, w.Body.String()
}

func assertOutcomePrivate(t *testing.T, outputs ...string) {
	t.Helper()
	for _, output := range outputs {
		if strings.Contains(output, "outcome-private") {
			t.Errorf("client-derived text in observation: %s", output)
		}
	}
}

func TestOutcomeForwardingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status           int
		observedStatus   int
		outcome          RequestOutcome
		wantLine         string
		wantErrorType    string
		wantBody         string
		wantPrimaryReads int32
		wantBackupReads  int32
		failed, failover uint64
		wantInterrupted  bool
	}{
		{name: "complete response", status: 200, observedStatus: 200, outcome: outcomeResponseReceived, wantLine: "primary", wantBody: "primary", wantPrimaryReads: 1},
		{name: "upstream 500", status: 500, observedStatus: 500, outcome: outcomeResponseReceived, wantLine: "primary", wantBody: "upstream error", wantPrimaryReads: 1, failed: 1},
		{name: "upstream 401", status: 401, observedStatus: 401, outcome: outcomeResponseReceived, wantLine: "primary", wantBody: "upstream error", wantPrimaryReads: 1},
		{name: "configured route status", status: 524, observedStatus: 524, outcome: outcomeResponseReceived, wantLine: "primary", wantBody: "upstream error", wantPrimaryReads: 1, failed: 1},
		{name: "POST fully read then EOF", status: 502, outcome: outcomeResultUnknown, wantErrorType: "linkgate_upstream_result_unknown", wantPrimaryReads: 1, failed: 1},
		{name: "header timeout", status: 502, outcome: outcomeResultUnknown, wantErrorType: "linkgate_upstream_result_unknown", wantPrimaryReads: 1, failed: 1},
		{name: "malformed response echoes path", status: 502, outcome: outcomeResultUnknown, wantErrorType: "linkgate_upstream_result_unknown", wantPrimaryReads: 1, failed: 1},
		{name: "stream truncated", status: 200, observedStatus: 200, outcome: outcomeResponseInterrupted, wantLine: "primary", wantBody: "partial", wantPrimaryReads: 1, failed: 1, wantInterrupted: true},
		{name: "stream idle", status: 200, observedStatus: 200, outcome: outcomeResponseInterrupted, wantLine: "primary", wantBody: "partial", wantPrimaryReads: 1, failed: 1, wantInterrupted: true},
		{name: "body rejected locally", status: 413, observedStatus: 413, outcome: outcomeLocalRejected, wantBody: "request body too large\n", failed: 1},
		{name: "no eligible line", status: 503, observedStatus: 503, outcome: outcomeLocalRejected, wantBody: "no upstream configured\n", failed: 1},
		{name: "dial failure", status: 502, outcome: outcomeConnectFailed, wantErrorType: "linkgate_upstream_unreachable", failed: 1, failover: 1},
		{name: "dial failure then backup receives once", status: 200, observedStatus: 200, outcome: outcomeResponseReceived, wantLine: "backup", wantBody: "backup", wantBackupReads: 1, failover: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var primaryHits, primaryReads, backupHits, backupReads atomic.Int32
			read := func(r *http.Request, calls, reads *atomic.Int32) {
				calls.Add(1)
				data, err := io.ReadAll(r.Body)
				if err != nil || string(data) != outcomePayload || r.Method != http.MethodPost ||
					r.URL.Path != "/outcome-private/route" || r.URL.RawQuery != outcomeQuery || r.UserAgent() != outcomeUA {
					t.Errorf("upstream test fixture did not receive the original POST: %v", err)
					return
				}
				reads.Add(1)
			}
			primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				read(r, &primaryHits, &primaryReads)
				switch tc.name {
				case "POST fully read then EOF", "malformed response echoes path":
					conn, rw, err := http.NewResponseController(w).Hijack()
					if err != nil {
						t.Error(err)
						return
					}
					defer conn.Close()
					if tc.name == "malformed response echoes path" {
						_, _ = rw.WriteString("HTTP/1.1 200 OK\r\n" + r.URL.RequestURI() + "\r\n\r\n")
						_ = rw.Flush()
					}
				case "header timeout":
					<-r.Context().Done()
				case "stream truncated", "stream idle":
					w.Header().Set("Content-Length", "100")
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "partial")
					if err := http.NewResponseController(w).Flush(); err != nil {
						t.Error(err)
					}
					if tc.name == "stream idle" {
						<-r.Context().Done()
					}
				case "upstream 500", "upstream 401", "configured route status":
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, "upstream error")
				default:
					_, _ = io.WriteString(w, "primary")
				}
			}))
			defer primary.Close()
			backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				read(r, &backupHits, &backupReads)
				_, _ = io.WriteString(w, "backup")
			}))
			defer backup.Close()
			cfg := testConfig(
				UpstreamConfig{Name: "primary", URL: primary.URL, Priority: intPtr(10), FailureStatuses: []int{524}},
				UpstreamConfig{Name: "backup", URL: backup.URL, Priority: intPtr(20)},
			)
			cfg.DataDir = t.TempDir()
			if tc.name == "body rejected locally" {
				cfg.Buffer.MaxRequestBytes = int64(len(outcomePayload) - 1)
				cfg.Buffer.SpillThreshold = cfg.Buffer.MaxRequestBytes
			}
			if tc.name == "no eligible line" {
				for i := range cfg.Groups[0].Upstreams {
					cfg.Groups[0].Upstreams[i].MaxBodyBytes = int64(len(outcomePayload) - 1)
				}
			}
			if tc.name == "header timeout" {
				cfg.HTTP.ResponseHeaderTimeout = Duration{150 * time.Millisecond}
			}
			if tc.name == "stream idle" {
				cfg.HTTP.StreamIdleTimeout = Duration{200 * time.Millisecond}
			}
			engine, store, events := testEngine(t, cfg)
			admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
			finished := make(chan struct{}, 1)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer func() { finished <- struct{}{} }()
				engine.Handler("test").ServeHTTP(w, r)
			}))
			defer proxy.Close()
			if tc.name == "dial failure" || tc.name == "dial failure then backup receives once" {
				primary.Close()
			}
			if tc.name == "dial failure" {
				backup.Close()
			}

			client := proxy.Client()
			client.Timeout = 3 * time.Second
			resp, err := client.Do(newOutcomeRequest(t, t.Context(), proxy.URL, outcomePayload))
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body, readErr := io.ReadAll(resp.Body)
			waitSignal(t, finished)
			if resp.StatusCode != tc.status || (readErr != nil) != tc.wantInterrupted {
				t.Fatalf("client = %d %q, read error %v", resp.StatusCode, body, readErr)
			}
			if tc.wantErrorType == "" && string(body) != tc.wantBody {
				t.Fatalf("client body = %q, want %q", body, tc.wantBody)
			}
			if tc.wantErrorType != "" {
				wantRoute := "primary"
				if tc.outcome == outcomeConnectFailed {
					wantRoute = "backup"
				}
				var obs struct {
					Error struct {
						Type, Upstream, Group, Message string
						Outcome                        RequestOutcome
					}
				}
				if err := json.Unmarshal(body, &obs); err != nil || obs.Error.Type != tc.wantErrorType ||
					obs.Error.Outcome != tc.outcome || obs.Error.Upstream != wantRoute || obs.Error.Group != "test" ||
					(tc.outcome == outcomeResultUnknown && !strings.Contains(obs.Error.Message, resultUnknownMessage)) {
					t.Fatalf("proxy error = %s (%v)", body, err)
				}
			}
			if primaryHits.Load() != tc.wantPrimaryReads || primaryReads.Load() != tc.wantPrimaryReads ||
				backupHits.Load() != tc.wantBackupReads || backupReads.Load() != tc.wantBackupReads {
				t.Fatalf("attempts/full reads primary=%d/%d backup=%d/%d", primaryHits.Load(), primaryReads.Load(), backupHits.Load(), backupReads.Load())
			}
			stats, statsJSON := outcomeStats(t, admin)
			if stats.Total != 1 || stats.Failed != tc.failed || stats.Success != 1-tc.failed || stats.Canceled != 0 ||
				stats.Failover != tc.failover || len(stats.UALines) != 1 {
				t.Fatalf("legacy stats changed: %+v", stats)
			}
			row := stats.UALines[0]
			var counts requestOutcomeCounts
			counts.record(tc.outcome)
			if row.Line != tc.wantLine || row.UA != "curl" || row.Count != 1 || row.Failed != tc.failed || row.LastAt.IsZero() || row.Outcomes != counts {
				t.Fatalf("UA row = %+v, want line %q and outcomes %+v", row, tc.wantLine, counts)
			}
			all, eventsJSON := outcomeEvents(t, admin)
			var terminal []Event
			for _, event := range all {
				if event.Outcome != "" && event.Kind != "failover" {
					terminal = append(terminal, event)
				}
			}
			if len(terminal) != 1 || terminal[0].Outcome != tc.outcome || terminal[0].Status != tc.observedStatus || terminal[0].RequestClass != "curl" {
				t.Fatalf("terminal events = %+v", terminal)
			}
			if tc.outcome == outcomeResultUnknown && (strings.Contains(eventsJSON, "未发出") || strings.Contains(eventsJSON, "连接未建立")) {
				t.Fatalf("misleading event: %s", eventsJSON)
			}
			assertOutcomePrivate(t, string(body), statsJSON, eventsJSON, testState(t, store, cfg, "primary").LastRequestError)
		})
	}
}

func TestOutcomeClientCancelStaysOutsideUARows(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		name := "before headers"
		if streaming {
			name = "during stream"
		}
		t.Run(name, func(t *testing.T) {
			entered, upstreamCanceled := make(chan struct{}), make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				if streaming {
					_, _ = io.WriteString(w, "partial")
					_ = http.NewResponseController(w).Flush()
				}
				close(entered)
				<-r.Context().Done()
				close(upstreamCanceled)
			}))
			defer up.Close()
			cfg := testConfig(UpstreamConfig{Name: "main", URL: up.URL})
			cfg.DataDir = t.TempDir()
			engine, store, events := testEngine(t, cfg)
			admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
			finished := make(chan struct{})
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(finished)
				engine.Handler("test").ServeHTTP(w, r)
			}))
			defer proxy.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			gotHeaders := make(chan struct{})
			req := newOutcomeRequest(t, ctx, proxy.URL, outcomePayload)
			go func() {
				resp, err := proxy.Client().Do(req)
				if err == nil {
					defer resp.Body.Close()
					close(gotHeaders)
					_, _ = io.Copy(io.Discard, resp.Body)
				}
			}()
			waitSignal(t, entered)
			wantStatus := 0
			if streaming {
				waitSignal(t, gotHeaders)
				wantStatus = http.StatusOK
			}
			cancel()
			waitSignal(t, upstreamCanceled)
			waitSignal(t, finished)
			stats, _ := outcomeStats(t, admin)
			state := testState(t, store, cfg, "main")
			if stats.Total != 1 || stats.Canceled != 1 || stats.Failed != 0 || stats.Success != 0 || stats.Failover != 0 || len(stats.UALines) != 0 || state.RequestsFailed != 0 {
				t.Fatalf("cancellation polluted stats: %+v / %+v", stats, state)
			}
			all, raw := outcomeEvents(t, admin)
			if len(all) != 1 || all[0].Outcome != outcomeClientCanceled || all[0].Status != wantStatus || all[0].RequestClass != "curl" {
				t.Fatalf("cancellation events = %+v", all)
			}
			assertOutcomePrivate(t, raw)
		})
	}
}

func TestOutcomeTraceAndLegacyRow(t *testing.T) {
	var at attemptTrace
	if got := at.failureOutcome(); got != outcomeLocalRejected || !at.failoverSafe() {
		t.Fatalf("preflight = %q", got)
	}
	trace := at.clientTrace()
	trace.GetConn("synthetic.invalid")
	if got := at.failureOutcome(); got != outcomeConnectFailed || !at.failoverSafe() {
		t.Fatalf("pre-connection failure = %q", got)
	}
	trace.ConnectDone("tcp", "synthetic.invalid", io.EOF)
	trace.GotConn(httptrace.GotConnInfo{})
	if got := at.failureOutcome(); got != outcomeResultUnknown || at.failoverSafe() {
		t.Fatalf("connected without WroteHeaders = %q", got)
	}

	cfg := testConfig(UpstreamConfig{Name: "main", URL: "http://127.0.0.1:1"})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	store.RecordRequestEnd(cfg, "test", outcomeUA, "", false, false)
	legacy, raw := outcomeStats(t, admin)
	if len(legacy.UALines) != 1 || strings.Contains(raw, `"outcomes"`) {
		t.Fatalf("legacy row invented evidence: %s", raw)
	}
	store.recordRequestOutcome(cfg, "test", outcomeUA, "", false, false, outcomeResultUnknown)
	store.recordRequestOutcome(cfg, "test", outcomeUA, "", false, false, outcomeLocalRejected)
	mixed, _ := outcomeStats(t, admin)
	if len(mixed.UALines) != 1 || mixed.UALines[0].Count != 3 || mixed.UALines[0].Failed != 3 || mixed.UALines[0].Line != "" ||
		mixed.UALines[0].Outcomes != (requestOutcomeCounts{ResultUnknown: 1, LocalRejected: 1}) {
		t.Fatalf("mixed outcomes changed legacy grouping: %+v", mixed)
	}
}
