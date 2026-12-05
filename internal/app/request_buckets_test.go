package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRequestMinuteRingBoundariesAndExpiry(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 0, 0, time.UTC)
	var ring requestMinuteRing
	for i := -120; i <= 0; i++ {
		ring.record(now.Add(time.Duration(i)*time.Minute), i%2 == 0)
	}
	ring.record(now.Add(59*time.Second), false)
	buckets := ring.snapshot(now)
	if len(buckets) != requestMinuteCount || !buckets[0].Minute.Equal(now.Add(-59*time.Minute)) || buckets[0].Failed != 1 {
		t.Fatalf("unexpected first bucket: count=%d", len(buckets))
	}
	if last := buckets[len(buckets)-1]; !last.Minute.Equal(now) || last.Success != 1 || last.Failed != 1 {
		t.Fatalf("current bucket = %+v", last)
	}
	if got := ring.snapshot(now.Add(59 * time.Minute)); len(got) != 1 || !got[0].Minute.Equal(now) {
		t.Fatalf("idle window = %+v", got)
	}
	if got := ring.snapshot(now.Add(time.Hour)); len(got) != 0 || got == nil {
		t.Fatalf("expired window = %+v", got)
	}
}

func TestRequestBucketsFollowProxyOutcomesAndReload(t *testing.T) {
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failure" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: dead.URL}, UpstreamConfig{Name: "backup", URL: up.URL})
	cfg.Health.FailThreshold = 5
	cfg.DataDir = t.TempDir()
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	h := engine.Handler("test")
	for i, path := range []string{"/ok", "/failure"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		expectCode(t, w, []int{http.StatusNoContent, http.StatusInternalServerError}[i])
	}
	store.SetEnabled("test", "primary", false)
	store.SetEnabled("test", "backup", false)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/undelivered", nil))
	expectCode(t, w, http.StatusServiceUnavailable)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/canceled", nil).WithContext(ctx))
	readGroup := func() GroupState {
		t.Helper()
		status := adminRequest(admin, http.MethodGet, "/__linkgate/v1/status", "")
		expectCode(t, status, http.StatusOK)
		var got struct{ Groups []GroupState }
		if err := json.Unmarshal(status.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Groups[0]
	}
	assertCounts := func(buckets []RequestBucket, ok, failed uint64) {
		t.Helper()
		var actualOK, actualFailed uint64
		for _, bucket := range buckets {
			if bucket.Minute.IsZero() || !bucket.Minute.Equal(bucket.Minute.Truncate(time.Minute)) {
				t.Fatalf("invalid minute: %+v", bucket)
			}
			actualOK += bucket.Success
			actualFailed += bucket.Failed
		}
		if buckets == nil || actualOK != ok || actualFailed != failed {
			t.Fatalf("success=%d failed=%d, want %d/%d; buckets=%+v", actualOK, actualFailed, ok, failed, buckets)
		}
	}
	g := readGroup()
	assertCounts(g.RequestBuckets, 1, 2) // includes the undelivered request, excludes canceled
	assertCounts(g.Upstreams[0].RequestBuckets, 0, 2)
	assertCounts(g.Upstreams[1].RequestBuckets, 1, 1)
	next := testConfig(UpstreamConfig{Name: "primary", URL: dead.URL, Comment: "same identity"}, UpstreamConfig{Name: "backup", URL: "http://replacement.invalid"})
	store.Load(next, configThresholds(next), store)
	admin.Update(next)
	store.RecordSuccess(cfg, "test", "primary", time.Millisecond) // stale generation
	store.RecordRequestEnd(cfg, "test", "curl", "primary", true, false)
	g = readGroup()
	assertCounts(g.RequestBuckets, 1, 2)
	assertCounts(g.Upstreams[0].RequestBuckets, 0, 2)
	assertCounts(g.Upstreams[1].RequestBuckets, 0, 0)
}
