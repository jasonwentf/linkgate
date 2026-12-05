package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type inflightTestBody struct {
	entered chan struct{}
	unblock <-chan struct{}
}

func (b *inflightTestBody) Read([]byte) (int, error) {
	close(b.entered)
	<-b.unblock
	return 0, io.EOF
}

func (*inflightTestBody) Close() error { return nil }

func TestInflightCountsBufferingAndForwardingButNotWaiters(t *testing.T) {
	forwarding := make(chan struct{}, 3)
	forwardUnblock := make(chan struct{})
	bufferUnblock := make(chan struct{})
	unblockBuffer, unblockForward := sync.OnceFunc(func() { close(bufferUnblock) }), sync.OnceFunc(func() { close(forwardUnblock) })
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		forwarding <- struct{}{}
		<-forwardUnblock
		w.WriteHeader(http.StatusNoContent)
	}))
	defer up.Close()
	defer unblockForward()
	defer unblockBuffer()
	line := UpstreamConfig{Name: "primary", URL: up.URL}
	cfg := testConfig(line)
	cfg.DataDir = t.TempDir()
	cfg.Buffer.MaxConcurrent, cfg.Buffer.GlobalMaxConcurrent = 2, 3
	cfg.HTTP.ResponseHeaderTimeout = Duration{10 * time.Second}
	cfg.Groups = append(cfg.Groups, GroupConfig{Name: "other", Listen: "127.0.0.1:18766", Upstreams: []UpstreamConfig{line}})
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	assertActive := func(global, first, other, globalLimit int, hasOther bool) {
		t.Helper()
		rec := adminRequest(admin, http.MethodGet, "/__linkgate/v1/status", "")
		expectCode(t, rec, http.StatusOK)
		var status struct{ Inflight inflightStatus }
		if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		got := status.Inflight
		oth, ok := got.PerGroup["other"]
		one, hasFirst := got.PerGroup["test"]
		if got.Global != global || one != first || oth != other || ok != hasOther || !hasFirst || got.GlobalLimit != globalLimit || got.PerGroupLimit != 2 {
			t.Fatalf("inflight = %+v, want global=%d test=%d other=%d present=%v global_limit=%d", got, global, first, other, hasOther, globalLimit)
		}
	}
	start := func(h http.Handler, req *http.Request) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.ServeHTTP(httptest.NewRecorder(), req)
		}()
		return done
	}
	assertActive(0, 0, 0, 3, true)
	h1, h2 := engine.Handler("test"), engine.Handler("other")
	done1 := start(h1, httptest.NewRequest(http.MethodGet, "/one", nil))
	done2 := start(h1, httptest.NewRequest(http.MethodGet, "/two", nil))
	waitSignal(t, forwarding)
	waitSignal(t, forwarding)
	body := &inflightTestBody{entered: make(chan struct{}), unblock: bufferUnblock}
	done3 := start(h2, httptest.NewRequest(http.MethodPost, "/buffer", body))
	waitSignal(t, body.entered)
	assertActive(3, 2, 1, 3, true)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitingBody := &inflightTestBody{entered: make(chan struct{}), unblock: bufferUnblock}
	waiter := start(h2, httptest.NewRequest(http.MethodPost, "/waiting", waitingBody).WithContext(ctx))
	otherLimiter := engine.group("other").sem
	deadline := time.Now().Add(5 * time.Second)
	for {
		if used, _, _ := otherLimiter.activity(); used == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("waiter did not acquire its service slot")
		}
		time.Sleep(time.Millisecond)
	}
	assertActive(3, 2, 1, 3, true)
	cancel()
	waitSignal(t, waiter)
	select {
	case <-waitingBody.entered:
		t.Fatal("a request that was waiting for the global slot buffered a body")
	default:
	}
	assertActive(3, 2, 1, 3, true)

	// A removed service remains counted while draining. The new global limit
	// may be below the number of already active requests.
	next := testConfig(line)
	next.Buffer.MaxConcurrent, next.Buffer.GlobalMaxConcurrent = 2, 2
	store.Load(next, configThresholds(next), store)
	if err := engine.Reload(next); err != nil {
		t.Fatal(err)
	}
	admin.Update(next)
	assertActive(3, 2, 1, 2, true)
	unblockBuffer()
	waitSignal(t, forwarding)
	unblockForward()
	waitSignal(t, done1)
	waitSignal(t, done2)
	waitSignal(t, done3)
	assertActive(0, 0, 0, 2, false)
}

func TestConcurrentInflightSnapshotsMatchActiveGroups(t *testing.T) {
	l := newConcurrencyLimit(16)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			group := []string{"first", "second", "third"}[i%3]
			for range 100 {
				if !l.acquire(context.Background(), group) {
					t.Error("failed to acquire an available slot")
					return
				}
				global, _, counts := l.activity()
				if counts[group] < 1 || global != counts["first"]+counts["second"]+counts["third"] {
					t.Errorf("torn snapshot: global=%d groups=%v", global, counts)
				}
				l.release(group)
			}
		})
	}
	wg.Wait()
	if global, _, counts := l.activity(); global != 0 || len(counts) != 0 {
		t.Fatalf("leaked slots: global=%d groups=%v", global, counts)
	}
}
