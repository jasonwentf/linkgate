package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestHealthCooldownAndRuntimeDisabledProbe(t *testing.T) {
	var hits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(503) }))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL})
	cfg.Health.Enabled = true
	cfg.Health.FailThreshold = 1
	_, store, events := testEngine(t, cfg)
	m := NewHealthMonitor(cfg, store, events, testLogger())
	m.probeAll(context.Background())
	m.probeAll(context.Background())
	if hits.Load() != 1 || store.Status("test", "primary") != StatusUnhealthy {
		t.Fatal("cooldown did not suppress immediate retry")
	}
	store.SetEnabled("test", "primary", false)
	m.probeAll(context.Background())
	if hits.Load() != 1 {
		t.Fatal("disabled upstream still probed")
	}
}

func TestProbeFailureLogsCompressRepeats(t *testing.T) {
	var status atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL})
	_, store, events := testEngine(t, cfg)
	var logs bytes.Buffer
	monitor := NewHealthMonitor(cfg, store, events, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	for _, code := range []int{503, 503, 503, 503, 502, 204, 503} {
		status.Store(int32(code))
		monitor.probeOne(context.Background(), cfg, "test", cfg.Groups[0].Upstreams[0], false)
	}
	decoder := json.NewDecoder(&logs)
	wantLevels := []string{"WARN", "WARN", "DEBUG", "DEBUG", "WARN", "INFO", "WARN"}
	wantCounts := []float64{1, 2, 3, 4, 5, 5, 1}
	for i, level := range wantLevels {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record["level"] != level || record["consecutive_failures"] != wantCounts[i] {
			t.Errorf("record %d = %+v, want level %s count %v", i, record, level, wantCounts[i])
		}
		for _, key := range []string{"group", "upstream", "class", "error", "latency_ms"} {
			if _, ok := record[key]; !ok {
				t.Errorf("record %d missing %s: %+v", i, key, record)
			}
		}
	}
	if decoder.More() {
		t.Fatal("unexpected extra log records")
	}
	// Periodic probes emit only health transitions, not per-probe events.
	for _, event := range events.Recent(0) {
		if event.Kind != "health" {
			t.Fatalf("periodic probe emitted %+v", event)
		}
	}
}

func TestProbeFailureLogsRetainIntermittentFailuresAtInfo(t *testing.T) {
	var status atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(int(status.Load()))
	}))
	defer up.Close()
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: up.URL}, UpstreamConfig{Name: "backup", URL: up.URL})
	cfg.Health.FailThreshold = 3
	_, store, events := testEngine(t, cfg)
	var logs bytes.Buffer
	monitor := NewHealthMonitor(cfg, store, events, slog.New(slog.NewJSONHandler(&logs, nil)))
	for _, code := range []int{204, 503, 503, 204, 503} {
		status.Store(int32(code))
		monitor.probeOne(context.Background(), cfg, "test", cfg.Groups[0].Upstreams[0], false)
	}
	// A different upstream and a new config generation must each warn anew.
	monitor.probeOne(context.Background(), cfg, "test", cfg.Groups[0].Upstreams[1], false)
	monitor.Update(cfg)
	monitor.probeOne(context.Background(), cfg, "test", cfg.Groups[0].Upstreams[0], false)
	decoder := json.NewDecoder(&logs)
	for i, level := range []string{"WARN", "INFO", "WARN", "WARN", "WARN"} {
		var record map[string]any
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record["level"] != level {
			t.Errorf("record %d = %+v, want %s", i, record, level)
		}
		if i == 1 && (record["msg"] != "probe recovered" || record["consecutive_failures"] != float64(2)) {
			t.Errorf("missing failed-run summary: %+v", record)
		}
	}
	if decoder.More() {
		t.Fatal("repeated failure leaked through info-level filtering")
	}
}

func TestNewLoggerUsesRotation(t *testing.T) {
	cfg := Default()
	cfg.Log.File = filepath.Join(t.TempDir(), "kernel.log")
	cfg.Log.MaxSizeBytes = 256
	cfg.Log.MaxBackups = 3
	logger, closer, err := NewLogger(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		logger.Info("rotation integration", "iteration", i)
	}
	if err := closer.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(cfg.Log.File))
	if err != nil || len(entries) != 4 {
		t.Fatalf("logger did not rotate: files %d err %v", len(entries), err)
	}
}
