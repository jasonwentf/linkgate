package app

import (
	"encoding/json"
	"testing"
	"testing/synctest"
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
	if state := testState(t, store, cfg, "primary"); state.Status != StatusUnhealthy || state.ConsecutiveFailures != 2 || !state.LastRequestErrorCurrent {
		t.Fatalf("recovered or cleared the failure period too early: %+v", state)
	}
	store.RecordProbe("test", "primary", true, 0, "")
	if state := testState(t, store, cfg, "primary"); state.Status != StatusHealthy || state.ConsecutiveFailures != 0 || state.LastRequestErrorCurrent || state.LastRequestError != "write failed" {
		t.Fatalf("did not retain the historical error in a clean failure period: %+v", state)
	}
	store.RecordFailure(gen, "test", "primary", "new dial failure", 0)
	if state := testState(t, store, cfg, "primary"); state.Status != StatusHealthy || state.ConsecutiveFailures != 1 {
		t.Fatalf("one new failure immediately killed the recovered line: %+v", state)
	}
}

func TestStoreProbeDowngradeStartsNewRecoveryStreaks(t *testing.T) {
	for _, source := range []string{"request", "probe"} {
		t.Run(source, func(t *testing.T) {
			cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
			store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
			requestOK := func() { store.RecordSuccess(cfg, "test", "primary", 0) }
			probeOK := func() { store.RecordProbe("test", "primary", true, 0, "") }
			probeFail := func() { store.RecordProbe("test", "primary", false, 0, "probe timeout") }
			state := func() UpstreamState { return testState(t, store, cfg, "primary") }

			requestOK()
			requestOK()
			probeFail()
			if got := state(); got.Status != StatusHealthy || got.ConsecutiveSuccesses != 2 {
				t.Fatalf("a probe failure below threshold changed the request streak: %+v", got)
			}
			probeFail()
			down := state()
			if down.Status != StatusUnhealthy || down.ConsecutiveSuccesses != 0 || down.ProbeSuccesses != 0 || down.RequestsOK != 2 || down.ProbeFailures != 2 || down.LastProbeError != "probe timeout" {
				t.Fatalf("downgrade retained pre-failure successes or lost observations: %+v", down)
			}

			if source == "request" {
				requestOK()
				if got := state(); got.Status != StatusUnhealthy || got.ConsecutiveSuccesses != 1 {
					t.Fatalf("first post-downgrade request restored the route: %+v", got)
				}
				probeFail()
				probeFail()
				if got := state(); got.ConsecutiveSuccesses != 1 || !got.DownSince.Equal(down.DownSince) {
					t.Fatalf("probe failures restarted the existing failure period: %+v", got)
				}
				requestOK()
			} else {
				probeOK()
				store.RecordFailure(cfg, "test", "primary", "write failed", 0)
				probeOK()
				if got := state(); got.Status != StatusUnhealthy || got.ProbeSuccesses != 1 {
					t.Fatalf("request failure did not interrupt the probe recovery streak: %+v", got)
				}
				probeOK()
			}
			if got := state(); got.Status != StatusHealthy {
				t.Fatalf("fresh successes did not restore the route: %+v", got)
			}
		})
	}
}

func TestStoreRecoveryClearsFailurePeriod(t *testing.T) {
	for _, source := range []string{"probe", "request"} {
		t.Run(source, func(t *testing.T) {
			cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
			store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
			const reason = string(CertificateReasonHostnameMismatch)
			for i := 0; i < 37; i++ {
				store.RecordFailure(cfg, "test", "primary", "old dial failure", 0, reason)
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
			if partial.Status != StatusUnhealthy || !partial.LastRequestErrorCurrent || !partial.LastSuccessAt.Equal(before.LastSuccessAt) || partial.LastObservedSuccessAt.Before(before.LastRequestErrorAt) {
				t.Fatalf("first success ended the failure period or lost the observation: %+v", partial)
			}
			if partial.LastRequestError != before.LastRequestError || partial.LastRequestReason != reason || !partial.LastRequestErrorAt.Equal(before.LastRequestErrorAt) {
				t.Fatalf("first success changed the recorded request error: %+v", partial)
			}
			if source == "probe" && (partial.ConsecutiveFailures != 37 || partial.LastProbeError != "") {
				t.Fatalf("probe cleared request failure period prematurely: %+v", partial)
			}
			succeed()
			after := testState(t, store, cfg, "primary")
			if after.Status != StatusHealthy || after.ConsecutiveFailures != 0 || after.ProbeFailures != 0 || after.LastRequestErrorCurrent || !after.DownSince.IsZero() || after.UpSince.IsZero() {
				t.Fatalf("recovery left stale failure state: %+v", after)
			}
			if after.LastRequestError != before.LastRequestError || after.LastRequestReason != reason || !after.LastRequestErrorAt.Equal(before.LastRequestErrorAt) || !after.LastSuccessAt.Equal(after.LastObservedSuccessAt) || !after.LastSuccessAt.After(after.LastRequestErrorAt) {
				t.Fatalf("recovery did not preserve the historical request error and its chronology: %+v", after)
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
			if fresh.Status != StatusHealthy || fresh.ConsecutiveFailures != 1 || fresh.ProbeFailures != 1 || fresh.LastRequestError != "new failure" || fresh.LastRequestReason != "" || !fresh.LastRequestErrorCurrent {
				t.Fatalf("fresh failures inherited an old count or were marked historical: %+v", fresh)
			}
			store.RecordFailure(cfg, "test", "primary", "new failure", 0)
			if got := store.Status("test", "primary"); got != StatusUnhealthy {
				t.Fatalf("new failure threshold no longer works: %s", got)
			}
		})
	}
}

func TestStoreRecoveryInSameClockTick(t *testing.T) {
	for _, tc := range []struct {
		name     string
		failures int
		probe    bool
	}{
		{name: "probe", failures: 2, probe: true},
		{name: "request", failures: 2},
		{name: "request on usable line", failures: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
				store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
				state := func() UpstreamState { return testState(t, store, cfg, "primary") }
				fail := func() { store.RecordFailure(cfg, "test", "primary", "dial failed", 0) }
				probe := func() { store.RecordProbe("test", "primary", true, 0, "") }
				request := func() { store.RecordSuccess(cfg, "test", "primary", 0) }

				request()
				previous := state().LastSuccessAt
				for range tc.failures {
					fail()
				}
				failureAt := state().LastRequestErrorAt
				probe()
				if got := state(); !got.LastRequestErrorCurrent || !got.LastSuccessAt.Equal(previous) || !got.LastObservedSuccessAt.Equal(failureAt) {
					t.Fatalf("same-tick probe should be observed without resolving the error: %+v", got)
				}

				if tc.probe {
					probe()
				} else {
					for range tc.failures {
						request()
					}
				}
				recovered := state()
				if !time.Now().Equal(failureAt) || recovered.LastRequestErrorCurrent || !recovered.LastSuccessAt.After(failureAt) || !recovered.LastSuccessAt.Equal(failureAt.Add(time.Nanosecond)) || !recovered.LastObservedSuccessAt.Equal(recovered.LastSuccessAt) {
					t.Fatalf("same-tick recovery should advance success by one nanosecond: %+v", recovered)
				}
				probe()
				if got := state(); !got.LastSuccessAt.Equal(recovered.LastSuccessAt) {
					t.Fatalf("following success in the same tick undid recovery chronology: %+v", got)
				}

				fail()
				probe()
				if got := state(); !got.LastRequestErrorCurrent || !got.LastSuccessAt.Equal(recovered.LastSuccessAt) || got.LastSuccessAt.After(got.LastRequestErrorAt) {
					t.Fatalf("new failure in the same tick should be current without advancing success: %+v", got)
				}
			})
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
	if state.LastRequestError != failure.LastRequestError || !state.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) || !state.LastRequestErrorCurrent {
		t.Fatalf("a different observation changed the recorded request error: %+v", state)
	}
	checkSnapshot := func(state UpstreamState, current bool) {
		t.Helper()
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		var snapshot struct {
			LastRequestErrorAt      time.Time `json:"last_request_error_at"`
			LastRequestErrorCurrent *bool     `json:"last_request_error_current"`
		}
		if err := json.Unmarshal(raw, &snapshot); err != nil || !snapshot.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) || snapshot.LastRequestErrorCurrent == nil || *snapshot.LastRequestErrorCurrent != current {
			t.Fatalf("request error chronology missing or incorrect in JSON: %s, %v", raw, err)
		}
	}
	store.RecordProbe("test", "primary", true, 0, "")
	state = testState(t, store, cfg, "primary")
	if state.Status != StatusHealthy || state.ConsecutiveFailures != 1 || !state.LastRequestErrorCurrent || !state.LastSuccessAt.IsZero() || !state.LastObservedSuccessAt.Equal(state.LastProbeAt) {
		t.Fatalf("initial probe success incorrectly resolved the first request failure: %+v", state)
	}
	checkSnapshot(state, true)

	next := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid", Kind: "cf"})
	store.Load(next, store.Thresholds(), store)
	store.RecordFailure(cfg, "test", "primary", "stale generation", 0)
	if got := testState(t, store, next, "primary"); got.LastRequestError != failure.LastRequestError || !got.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) || !got.LastRequestErrorCurrent {
		t.Fatalf("same-identity reload or stale generation changed the error: %+v", got)
	}
	store.RecordSuccess(next, "test", "primary", 0)
	history := testState(t, store, next, "primary")
	if history.LastRequestError != failure.LastRequestError || !history.LastRequestErrorAt.Equal(failure.LastRequestErrorAt) || history.LastRequestErrorCurrent {
		t.Fatalf("success did not retain the historical error: %+v", history)
	}
	checkSnapshot(history, false)

	reloaded := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store.Load(reloaded, store.Thresholds(), store)
	store.RecordProbe("test", "primary", false, 0, "probe failed")
	store.RecordProbe("test", "primary", false, 0, "probe failed")
	if got := testState(t, store, reloaded, "primary"); got.Status != StatusUnhealthy || got.LastRequestError != history.LastRequestError || got.LastRequestErrorCurrent || !got.LastSuccessAt.After(got.LastRequestErrorAt) {
		t.Fatalf("a new probe-only downgrade made an old request error current: %+v", got)
	}
	changed := testConfig(UpstreamConfig{Name: "primary", URL: "http://changed.invalid"})
	store.Load(changed, store.Thresholds(), store)
	if got := testState(t, store, changed, "primary"); !got.LastRequestErrorAt.IsZero() || got.LastRequestError != "" || got.LastRequestErrorCurrent {
		t.Fatalf("changed identity inherited the request error: %+v", got)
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
	if state.LastSuccessAt.IsZero() || !state.LastSuccessAt.Equal(state.LastRequestAt) || !state.LastObservedSuccessAt.Equal(state.LastSuccessAt) {
		t.Fatalf("request success timestamp = %+v", state)
	}
	store.RecordProbe("test", "primary", true, 0, "")
	state = testState(t, store, cfg, "primary")
	if !state.LastSuccessAt.Equal(state.LastProbeAt) || !state.LastObservedSuccessAt.Equal(state.LastSuccessAt) {
		t.Fatalf("probe success without request errors = %+v", state)
	}
	store.RecordFailure(cfg, "test", "primary", "request failed", 0)
	store.RecordProbe("test", "primary", false, 0, "probe failed")
	store.RecordHTTPError(cfg, "test", "primary", 0)
	store.RecordSelected(cfg, "test", "primary", false)
	if got := testState(t, store, cfg, "primary").LastSuccessAt; !got.Equal(state.LastSuccessAt) {
		t.Fatal("failure or selection advanced last_success_at")
	}
	store.RecordProbe("test", "primary", true, 0, "")
	beforeProbe := state.LastSuccessAt
	state = testState(t, store, cfg, "primary")
	if !state.LastSuccessAt.Equal(beforeProbe) || !state.LastObservedSuccessAt.Equal(state.LastProbeAt) || state.LastProbeError != "" || !state.LastRequestErrorCurrent {
		t.Fatalf("healthy probe should be observed without ending the request failure: %+v", state)
	}
	if state.LastSuccessAt.After(state.LastRequestErrorAt) {
		t.Fatal("legacy chronology would misclassify an active request error")
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		LastSuccessAt         time.Time `json:"last_success_at"`
		LastObservedSuccessAt time.Time `json:"last_observed_success_at"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil || !snapshot.LastSuccessAt.Equal(state.LastSuccessAt) || !snapshot.LastObservedSuccessAt.Equal(state.LastObservedSuccessAt) {
		t.Fatalf("success timestamps missing from JSON: %s, %v", raw, err)
	}
	// Same identity retains chronology on reload; a new destination starts clean.
	next := testConfig(UpstreamConfig{Name: "primary", URL: "http://upstream.invalid"})
	store.Load(next, store.Thresholds(), store)
	if got := testState(t, store, next, "primary"); !got.LastSuccessAt.Equal(state.LastSuccessAt) || !got.LastObservedSuccessAt.Equal(state.LastObservedSuccessAt) {
		t.Fatal("same-identity reload discarded success chronology")
	}
	store.RecordSuccess(cfg, "test", "primary", 0)
	if got := testState(t, store, next, "primary"); !got.LastSuccessAt.Equal(state.LastSuccessAt) || !got.LastObservedSuccessAt.Equal(state.LastObservedSuccessAt) {
		t.Fatal("stale generation advanced success chronology")
	}
	store.SetEnabled("test", "primary", false)
	store.RecordSuccess(next, "test", "primary", 0)
	store.RecordProbe("test", "primary", true, 0, "")
	if got := testState(t, store, next, "primary"); !got.LastSuccessAt.Equal(state.LastSuccessAt) || !got.LastObservedSuccessAt.Equal(state.LastObservedSuccessAt) {
		t.Fatal("disabled line advanced success chronology")
	}
	changed := testConfig(UpstreamConfig{Name: "primary", URL: "http://changed.invalid"})
	store.Load(changed, store.Thresholds(), store)
	if got := testState(t, store, changed, "primary"); !got.LastSuccessAt.IsZero() || !got.LastObservedSuccessAt.IsZero() || got.LastRequestError != "" {
		t.Fatalf("changed identity inherited chronology: %+v", got)
	}
}
