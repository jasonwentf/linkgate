package app

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProbeHistoryWrapAndReload(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://example.invalid"})
	store := NewStore(cfg, configThresholds(cfg))
	const extra = 10
	for i := range probeHistoryCapacity + extra {
		store.RecordProbe("test", "primary", true, time.Duration(i)*time.Millisecond, "")
	}
	assertRing := func(s *Store, count int, first, last uint64) {
		t.Helper()
		page, ok := s.queryProbes("test", "primary", time.Time{}, nil, probeHistoryCapacity)
		if !ok || len(page.Probes) != count || page.LastSeq != last || (count > 0 && page.Probes[0].Seq != first) {
			t.Fatalf("ring: found=%v count=%d last=%d, want count=%d first=%d last=%d", ok, len(page.Probes), page.LastSeq, count, first, last)
		}
	}
	last := uint64(probeHistoryCapacity + extra)
	assertRing(store, probeHistoryCapacity, extra+1, last)
	changed := testConfig(UpstreamConfig{Name: "primary", URL: "http://example.invalid", Comment: "same route"})
	store.Load(changed, configThresholds(changed), store)
	assertRing(store, probeHistoryCapacity, extra+1, last)
	old := store.View(changed)
	store.RecordProbe("test", "primary", true, time.Millisecond, "")
	assertRing(store, probeHistoryCapacity, extra+2, last+1)
	next := testConfig(UpstreamConfig{Name: "primary", URL: "http://new.example.invalid"})
	store.Load(next, configThresholds(next), store)
	assertRing(store, 0, 0, 0)
	store.RecordProbe("test", "primary", true, time.Millisecond, "")
	assertRing(store, 1, last+2, last+2)
	if r := &old.line("test", "primary").probes; r.at(r.count-1).seq != last+1 {
		t.Fatal("old generation's history was mutated")
	}
	assertRing(NewStore(next, configThresholds(next)), 0, 0, 0)
}

func TestProbeWindowAggregation(t *testing.T) {
	now := time.Now().UTC()
	cutoff := now.Add(-time.Hour)
	var r probeRing
	r.add(1, cutoff.Add(-time.Nanosecond), ProbeResult{LatencyMS: 999}, false)
	if w := r.window(cutoff); w.Total != 0 || w.Failed != 0 || w.SuccessRate != nil || w.P50MS != nil || w.P95MS != nil {
		t.Fatalf("empty window = %+v", w)
	}
	for i := 20; i > 0; i-- {
		r.add(uint64(22-i), cutoff.Add(time.Duration(20-i)*time.Minute), ProbeResult{OK: i%4 != 0, LatencyMS: int64(i)}, i == 8)
	}
	w := r.window(cutoff)
	if !w.Since.Equal(cutoff) || w.Total != 20 || w.Failed != 5 || *w.SuccessRate != 0.75 || *w.P50MS != 10.5 || *w.P95MS != 19 {
		t.Fatalf("window counts=%d/%d success=%.2f latency=%.2f/%d", w.Total, w.Failed, *w.SuccessRate, *w.P50MS, *w.P95MS)
	}
}

func TestProbeHistoryAdminPagingAuthAndSource(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL}, UpstreamConfig{Name: "secondary", URL: up.URL})
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	monitor := NewHealthMonitor(cfg, store, events, testLogger())
	admin.SetProber(monitor)
	path := "/__linkgate/v1/probes?group=test&upstream=primary"
	for _, token := range []string{"", "incorrect"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Linkgate-Token", token)
		w := httptest.NewRecorder()
		admin.Handler().ServeHTTP(w, r)
		expectCode(t, w, http.StatusUnauthorized)
	}
	cookieRequest := httptest.NewRequest(http.MethodGet, path, nil)
	cookieRequest.RemoteAddr = "127.0.0.1:12345"
	cookieRequest.AddCookie(&http.Cookie{Name: admin.cookieName(), Value: admin.Token()})
	cookieResponse := httptest.NewRecorder()
	admin.Handler().ServeHTTP(cookieResponse, cookieRequest)
	expectCode(t, cookieResponse, http.StatusOK)
	expectCode(t, adminRequest(admin, http.MethodPost, path, ""), http.StatusMethodNotAllowed)
	for _, suffix := range []string{"&after=-1", "&after=", "&window=5m", "&limit=0", "&limit=", "&limit=999999999999999999999"} {
		expectCode(t, adminRequest(admin, http.MethodGet, path+suffix, ""), http.StatusBadRequest)
	}
	expectCode(t, adminRequest(admin, http.MethodGet, "/__linkgate/v1/probes?group=test", ""), http.StatusBadRequest)
	expectCode(t, adminRequest(admin, http.MethodGet, "/__linkgate/v1/probes?group=test&upstream=missing", ""), http.StatusNotFound)
	readPage := func(suffix string) probePage {
		t.Helper()
		w := adminRequest(admin, http.MethodGet, path+suffix, "")
		expectCode(t, w, http.StatusOK)
		if strings.Contains(w.Body.String(), "private-probe-text") || strings.Contains(w.Body.String(), `"error"`) {
			t.Fatal("probe history exposed an error string")
		}
		var page probePage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Probes == nil {
			t.Fatal("expected array, not null")
		}
		return page
	}
	if p := readPage(""); len(p.Probes) != 0 || p.LastSeq != 0 || p.HasMore {
		t.Fatalf("empty page = %+v", p)
	}
	// Seed aged samples to exercise time filters without waiting on the wall clock.
	store.probeSeq = 2
	r := &store.get("test", "primary").probes
	r.add(1, time.Now().Add(-time.Hour-time.Minute), ProbeResult{Error: "private-probe-text", Reason: "private-probe-text"}, false)
	r.add(2, time.Now().Add(-20*time.Minute), unreachableProbeError(time.Millisecond, &net.DNSError{Err: "private-probe-text"}), false)
	store.RecordProbe("test", "secondary", true, time.Millisecond, "") // gap in the line's sequence
	monitor.probeOne(context.Background(), cfg, "test", cfg.Groups[0].Upstreams[0], false)
	store.SetEnabled("test", "primary", false)
	expectCode(t, adminRequest(admin, http.MethodPost, "/__linkgate/v1/probe?group=test&upstream=primary", ""), http.StatusOK)
	if got := store.Status("test", "primary"); got != StatusDisabled {
		t.Fatalf("manual probe changed disabled health: %s", got)
	}
	if p := readPage("&limit=1"); len(p.Probes) != 1 || p.Probes[0].Source != "manual" || p.Probes[0].Seq != 5 || p.HasMore {
		t.Fatalf("latest page = %+v", p)
	}
	if p := readPage("&window=15m"); len(p.Probes) != 2 || p.Probes[0].Source != "periodic" || p.Probes[1].Source != "manual" || p.Probes[0].Reason != "http_status" || p.Probes[0].OK || !p.Probes[0].Reach || p.Probes[0].Class != "auth" || p.Probes[0].HTTPStatus != 401 {
		t.Fatalf("recent page = %+v", p)
	}
	if p := readPage("&window=1h&limit=1000"); len(p.Probes) != 3 || p.Probes[0].Seq != 2 || p.Probes[0].Reason != "dns" {
		t.Fatalf("hour page = %+v", p)
	}
	first := readPage("&window=run&after=0&limit=2")
	if len(first.Probes) != 2 || first.Probes[0].Seq != 1 || first.Probes[0].Reason != "other" || first.LastSeq != 2 || !first.HasMore {
		t.Fatalf("first page = %+v", first)
	}
	second := readPage(fmt.Sprintf("&window=run&after=%d&limit=2", first.LastSeq))
	if len(second.Probes) != 2 || second.Probes[0].Seq != 4 || second.LastSeq != 5 || second.HasMore {
		t.Fatalf("second page = %+v", second)
	}
	if p := readPage("&after=5"); len(p.Probes) != 0 || p.LastSeq != 5 || p.HasMore {
		t.Fatalf("empty incremental page = %+v", p)
	}
	status := adminRequest(admin, http.MethodGet, "/__linkgate/v1/status", "")
	expectCode(t, status, http.StatusOK)
	var result struct{ Groups []GroupState }
	if err := json.Unmarshal(status.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if w := result.Groups[0].Upstreams[0].ProbeWindow; w == nil || w.Total != 3 || w.Failed != 3 || *w.SuccessRate != 0 {
		t.Fatalf("status window = %+v", w)
	}
}

func TestProbeHistoryTransportReasons(t *testing.T) {
	for _, tt := range []struct {
		result ProbeResult
		want   string
	}{
		{probeBudgetExhausted(time.Second, time.Second), "timeout"},
		{unreachableProbeError(0, context.Canceled), "canceled"},
		{unreachableProbeError(0, context.DeadlineExceeded), "timeout"},
		{unreachableProbeError(0, &net.OpError{Op: "dial", Err: context.Canceled}), "canceled"},
		{unreachableProbeError(0, &net.OpError{Op: "dial", Err: fmt.Errorf("private-probe-text")}), "connect"},
		{unreachableProbeError(0, x509.UnknownAuthorityError{}), "tls_unknown_authority"},
	} {
		var r probeRing
		r.add(1, time.Now(), tt.result, false)
		if got := r.at(0).observation().Reason; got != tt.want {
			t.Errorf("reason = %q, want %q", got, tt.want)
		}
	}
}

func TestConcurrentProbeHistoryWritesAndReads(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://example.invalid"})
	store := NewStore(cfg, configThresholds(cfg))
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				store.RecordProbe("test", "primary", true, time.Millisecond, "")
				store.snapshot(cfg, true)
				store.queryProbes("test", "primary", time.Time{}, nil, 10)
			}
		})
	}
	wg.Wait()
	p, _ := store.queryProbes("test", "primary", time.Time{}, nil, probeHistoryCapacity)
	if p.LastSeq != 800 || len(p.Probes) != probeHistoryCapacity {
		t.Fatalf("concurrent appends left count=%d seq=%d", len(p.Probes), p.LastSeq)
	}
	for i, observation := range p.Probes {
		if want := uint64(800 - probeHistoryCapacity + 1 + i); observation.Seq != want {
			t.Fatalf("sample %d: seq = %d, want %d", i, observation.Seq, want)
		}
	}
}
