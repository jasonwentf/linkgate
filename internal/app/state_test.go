package app

import (
	"encoding/json"
	"testing"
	"time"
)

func TestStoreRequestHealthThresholds(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store := NewStore(cfg, Thresholds{FailThreshold: 3, RecoverThreshold: 2})
	gen := store.Config()
	check := func(status HealthStatus, failures, successes int) UpstreamState {
		t.Helper()
		state := testState(t, store, cfg, "primary")
		if state.Status != status || state.ConsecutiveFailures != failures || state.ConsecutiveSuccesses != successes {
			t.Fatalf("state = (%s, failures=%d, successes=%d), want (%s, %d, %d)", state.Status, state.ConsecutiveFailures, state.ConsecutiveSuccesses, status, failures, successes)
		}
		return state
	}

	check(StatusUnknown, 0, 0)
	store.RecordSuccess(gen, "test", "primary", 0)
	check(StatusHealthy, 0, 1) // 从未探测过：一次成功即可用
	store.RecordFailure(gen, "test", "primary", "dial failed", 0)
	check(StatusHealthy, 1, 0)
	store.RecordSuccess(gen, "test", "primary", 0)
	check(StatusHealthy, 0, 1) // 成功会中断失败计数
	for i := 1; i <= 3; i++ {
		store.RecordFailure(gen, "test", "primary", "dial failed", 0)
		want := StatusHealthy
		if i == 3 {
			want = StatusUnhealthy
		}
		check(want, i, 0)
	}
	if store.IsUsable("test", "primary") {
		t.Error("unhealthy line still usable")
	}
	// 恢复阈值只用于判死之后。
	store.RecordSuccess(gen, "test", "primary", 0)
	check(StatusUnhealthy, 0, 1)
	store.RecordSuccess(gen, "test", "primary", 0)
	check(StatusHealthy, 0, 2)
}

func TestStoreProbeAndRequestCountersAreIndependent(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
	gen := store.Config()
	store.RecordSuccess(gen, "test", "primary", 0)

	// 轻量探针成功不能冲掉真实请求的失败计数。
	store.RecordFailure(gen, "test", "primary", "write failed", 0)
	store.RecordProbe("test", "primary", true, 0, "")
	state := testState(t, store, cfg, "primary")
	if state.ConsecutiveFailures != 1 || state.ProbeSuccesses != 1 || state.Status != StatusHealthy {
		t.Fatalf("probe success clobbered request failures: %+v", state)
	}

	// 再来一次真实失败就应判死，即使探针仍然成功。
	store.RecordFailure(gen, "test", "primary", "write failed", 0)
	if state := testState(t, store, cfg, "primary"); state.Status != StatusUnhealthy {
		t.Fatalf("status = %s, want unhealthy", state.Status)
	}

	// 恢复要探针连续成功两次。
	store.RecordProbe("test", "primary", true, 0, "")
	if state := testState(t, store, cfg, "primary"); state.Status != StatusUnhealthy || state.ConsecutiveFailures != 2 || state.LastRequestError == "" {
		t.Fatalf("recovered or cleared the failure period too early: %+v", state)
	}
	store.RecordProbe("test", "primary", true, 0, "")
	if state := testState(t, store, cfg, "primary"); state.Status != StatusHealthy || state.ConsecutiveFailures != 0 || state.LastRequestError != "" {
		t.Fatalf("did not start a clean failure period: %+v", state)
	}
	store.RecordFailure(gen, "test", "primary", "new dial failure", 0)
	if state := testState(t, store, cfg, "primary"); state.Status != StatusHealthy || state.ConsecutiveFailures != 1 {
		t.Fatalf("one new failure immediately killed the recovered line: %+v", state)
	}
}

func TestStoreRecoveryClearsFailurePeriod(t *testing.T) {
	for _, source := range []string{"probe", "request"} {
		t.Run(source, func(t *testing.T) {
			cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
			store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
			for i := 0; i < 37; i++ {
				store.RecordFailure(cfg, "test", "primary", "old dial failure", 0)
			}
			store.RecordProbe("test", "primary", false, 0, "old probe failure")
			store.RecordProbe("test", "primary", false, 0, "old probe failure")
			before := testState(t, store, cfg, "primary")
			if before.Status != StatusUnhealthy || before.LastRequestError == "" || before.LastProbeError == "" {
				t.Fatalf("missing failure setup: %+v", before)
			}
			succeed := func() {
				if source == "probe" {
					store.RecordProbe("test", "primary", true, 0, "")
				} else {
					store.RecordSuccess(cfg, "test", "primary", 0)
				}
			}
			succeed()
			partial := testState(t, store, cfg, "primary")
			if partial.Status != StatusUnhealthy || partial.LastSuccessAt.IsZero() || partial.LastSuccessAt.Before(before.LastRequestAt) {
				t.Fatalf("first success bypassed recovery threshold or lost timestamp: %+v", partial)
			}
			if source == "probe" && (partial.ConsecutiveFailures != 37 || partial.LastRequestError != before.LastRequestError || partial.LastProbeError != "") {
				t.Fatalf("probe cleared request failure period prematurely: %+v", partial)
			}
			succeed()
			after := testState(t, store, cfg, "primary")
			if after.Status != StatusHealthy || after.ConsecutiveFailures != 0 || after.ProbeFailures != 0 || after.LastRequestError != "" || !after.DownSince.IsZero() || after.UpSince.IsZero() {
				t.Fatalf("recovery left stale failure state: %+v", after)
			}
			if after.RequestsFailed != 37 || after.RequestsOK != map[string]uint64{"probe": 0, "request": 2}[source] {
				t.Fatalf("recovery changed lifetime totals: %+v", after)
			}
			if source == "request" && after.LastProbeError != before.LastProbeError {
				t.Fatal("request success must not fabricate a successful probe")
			}
			// Both sources must start a fresh failure threshold after recovery.
			store.RecordFailure(cfg, "test", "primary", "new failure", 0)
			store.RecordProbe("test", "primary", false, 0, "new probe failure")
			fresh := testState(t, store, cfg, "primary")
			if fresh.Status != StatusHealthy || fresh.ConsecutiveFailures != 1 || fresh.ProbeFailures != 1 || fresh.LastRequestError != "new failure" {
				t.Fatalf("fresh failures inherited an old count: %+v", fresh)
			}
			store.RecordFailure(cfg, "test", "primary", "new failure", 0)
			if got := store.Status("test", "primary"); got != StatusUnhealthy {
				t.Fatalf("new failure threshold no longer works: %s", got)
			}
		})
	}
}

func TestStoreLastRequestErrorAtLifecycle(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
	if got := testState(t, store, cfg, "primary").LastRequestErrorAt; !got.IsZero() {
		t.Fatal("new line has a fictitious request error time")
	}

	store.RecordFailure(cfg, "test", "primary", "request failed", 0)
	failure := testState(t, store, cfg, "primary")
	if failure.LastRequestErrorAt.IsZero() || !failure.LastRequestErrorAt.Equal(failure.LastRequestAt) {
		t.Fatalf("missing request failure timestamp: %+v", failure)
	}
	store.RecordSelected(cfg, "test", "primary", false)
	store.RecordHTTPError(cfg, "test", "primary", 0)
	store.RecordProbe("test", "primary", false, 0, "probe failed")
	state := testState(t, store, cfg, "primary")
	if state.LastRequestError != failure.LastRequestError || !state.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) {
		t.Fatalf("a different observation changed the recorded request error: %+v", state)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		LastRequestErrorAt time.Time `json:"last_request_error_at"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || !snapshot.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) {
		t.Fatalf("last_request_error_at missing from JSON: %s, %v", raw, err)
	}

	next := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid", Kind: "cf"})
	store.Load(next, store.Thresholds(), store)
	store.RecordFailure(cfg, "test", "primary", "stale generation", 0)
	if got := testState(t, store, next, "primary"); got.LastRequestError != failure.LastRequestError || !got.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) {
		t.Fatalf("same-identity reload or stale generation changed the error: %+v", got)
	}
	store.RecordSuccess(next, "test", "primary", 0)
	if got := testState(t, store, next, "primary"); got.LastRequestError != "" || !got.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) {
		t.Fatalf("success changed historical error time: %+v", got)
	}
	changed := testConfig(UpstreamConfig{Name: "primary", URL: "http://changed.invalid"})
	store.Load(changed, store.Thresholds(), store)
	if got := testState(t, store, changed, "primary").LastRequestErrorAt; !got.IsZero() {
		t.Fatal("changed identity inherited last_request_error_at")
	}
}

func TestStoreLastSuccessAtLifecycle(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
	if got := testState(t, store, cfg, "primary").LastSuccessAt; !got.IsZero() {
		t.Fatal("new line has a fictitious success")
	}
	store.RecordSuccess(cfg, "test", "primary", 0)
	state := testState(t, store, cfg, "primary")
	if state.LastSuccessAt.IsZero() || !state.LastSuccessAt.Equal(state.LastRequestAt) {
		t.Fatalf("request success timestamp = %+v", state)
	}
	store.RecordFailure(cfg, "test", "primary", "request failed", 0)
	store.RecordProbe("test", "primary", false, 0, "probe failed")
	store.RecordHTTPError(cfg, "test", "primary", 0)
	store.RecordSelected(cfg, "test", "primary", false)
	if got := testState(t, store, cfg, "primary").LastSuccessAt; !got.Equal(state.LastSuccessAt) {
		t.Fatal("failure or selection advanced last_success_at")
	}
	store.RecordProbe("test", "primary", true, 0, "")
	state = testState(t, store, cfg, "primary")
	if !state.LastSuccessAt.Equal(state.LastProbeAt) || state.LastProbeError != "" || state.LastRequestError == "" {
		t.Fatalf("healthy probe should retain independent request error but supersede its timestamp: %+v", state)
	}
	if state.LastSuccessAt.Before(state.LastRequestAt) {
		t.Fatal("probe success is older than the request error")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		LastSuccessAt time.Time `json:"last_success_at"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || !snapshot.LastSuccessAt.Equal(state.LastSuccessAt) {
		t.Fatalf("last_success_at missing from JSON: %s, %v", raw, err)
	}
	// Same identity retains chronology on reload; a new destination starts clean.
	next := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store.Load(next, store.Thresholds(), store)
	if got := testState(t, store, next, "primary").LastSuccessAt; !got.Equal(state.LastSuccessAt) {
		t.Fatal("same-identity reload discarded last_success_at")
	}
	store.RecordSuccess(cfg, "test", "primary", 0)
	if got := testState(t, store, next, "primary").LastSuccessAt; !got.Equal(state.LastSuccessAt) {
		t.Fatal("stale generation advanced last_success_at")
	}
	store.SetEnabled("test", "primary", false)
	store.RecordSuccess(next, "test", "primary", 0)
	store.RecordProbe("test", "primary", true, 0, "")
	if got := testState(t, store, next, "primary").LastSuccessAt; !got.Equal(state.LastSuccessAt) {
		t.Fatal("disabled line advanced last_success_at")
	}
	changed := testConfig(UpstreamConfig{Name: "primary", URL: "http://changed.invalid"})
	store.Load(changed, store.Thresholds(), store)
	if got := testState(t, store, changed, "primary"); !got.LastSuccessAt.IsZero() || got.LastRequestError != "" {
		t.Fatalf("changed identity inherited chronology: %+v", got)
	}
}
