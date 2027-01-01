package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestProbeSuppressionWindowsAndEligibility(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "line", URL: "http://line.invalid"})
	cfg.Health.SuppressOnRecentSuccess = true
	cfg.Health.Interval = Duration{30 * time.Second}
	store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
	store.RecordProbeResult("test", "line", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	store.RecordQualifiedSuccess(cfg, "test", "line")
	up := cfg.Groups[0].Upstreams[0]
	now := time.Now()

	setTimes := func(successAge, probeAge time.Duration) {
		t.Helper()
		store.mu.Lock()
		rt := store.get("test", "line")
		rt.LastQualifiedSuccessAt = now.Add(-successAge)
		rt.LastProbeAt = now.Add(-probeAge)
		store.mu.Unlock()
	}
	for _, tc := range []struct {
		name       string
		successAge time.Duration
		probeAge   time.Duration
		want       bool
	}{
		{name: "inside both windows", successAge: time.Second, probeAge: 4 * time.Minute, want: true},
		{name: "success at interval boundary", successAge: 30 * time.Second, probeAge: time.Second},
		{name: "probe at five minute safety boundary", successAge: time.Second, probeAge: 5 * time.Minute},
		{name: "one nanosecond before safety boundary", successAge: time.Second, probeAge: 5*time.Minute - time.Nanosecond, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setTimes(tc.successAge, tc.probeAge)
			if got := store.ShouldSuppressProbe(cfg, "test", up, now); got != tc.want {
				t.Fatalf("ShouldSuppressProbe() = %v, want %v", got, tc.want)
			}
		})
	}

	// When I exceeds five minutes, the periodic interval itself is the bound.
	cfg.Health.Interval = Duration{10 * time.Minute}
	for _, tc := range []struct {
		name       string
		successAge time.Duration
		probeAge   time.Duration
		want       bool
	}{
		{name: "long interval inside boundary", successAge: 10*time.Minute - time.Nanosecond, probeAge: 10*time.Minute - time.Nanosecond, want: true},
		{name: "long interval success boundary", successAge: 10 * time.Minute, probeAge: time.Second},
		{name: "long interval probe boundary", successAge: time.Second, probeAge: 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setTimes(tc.successAge, tc.probeAge)
			if got := store.ShouldSuppressProbe(cfg, "test", up, now); got != tc.want {
				t.Fatalf("ShouldSuppressProbe() = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("unknown is not suppressed", func(t *testing.T) {
		setTimes(time.Second, time.Second)
		store.mu.Lock()
		store.get("test", "line").Status = StatusUnknown
		store.mu.Unlock()
		if store.ShouldSuppressProbe(cfg, "test", up, now) {
			t.Fatal("unknown line was suppressed")
		}
	})
	t.Run("unhealthy is not suppressed", func(t *testing.T) {
		store.mu.Lock()
		rt := store.get("test", "line")
		rt.Status, rt.LastProbeOK = StatusUnhealthy, true
		store.mu.Unlock()
		if store.ShouldSuppressProbe(cfg, "test", up, now) {
			t.Fatal("unhealthy line was suppressed")
		}
	})
	t.Run("failed latest probe is not suppressed", func(t *testing.T) {
		store.mu.Lock()
		rt := store.get("test", "line")
		rt.Status, rt.LastProbeOK = StatusHealthy, false
		store.mu.Unlock()
		if store.ShouldSuppressProbe(cfg, "test", up, now) {
			t.Fatal("line with failed latest probe was suppressed")
		}
	})
	t.Run("disabled line is not suppressed", func(t *testing.T) {
		store.mu.Lock()
		rt := store.get("test", "line")
		rt.Status, rt.LastProbeOK, rt.Enabled = StatusHealthy, true, false
		store.mu.Unlock()
		if store.ShouldSuppressProbe(cfg, "test", up, now) {
			t.Fatal("disabled line was suppressed")
		}
	})
}

func TestProbeSuppressionSwitchInheritanceAndHotReload(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "line", URL: "http://line.invalid"})
	cfg.Health.SuppressOnRecentSuccess = true
	store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
	store.RecordProbeResult("test", "line", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	store.RecordQualifiedSuccess(cfg, "test", "line")
	monitor := NewHealthMonitor(cfg, store, NewEventLog(10), testLogger())
	up := cfg.Groups[0].Upstreams[0]
	if !store.ShouldSuppressProbe(cfg, "test", up, time.Now()) {
		t.Fatal("nil line override did not inherit global true")
	}

	clone := func(source *Config) *Config {
		copy := *source
		copy.Groups = append([]GroupConfig(nil), source.Groups...)
		copy.Groups[0].Upstreams = append([]UpstreamConfig(nil), source.Groups[0].Upstreams...)
		return &copy
	}
	apply := func(next *Config, want bool) {
		t.Helper()
		store.Load(next, Thresholds{FailThreshold: 2, RecoverThreshold: 2}, store)
		monitor.Update(next)
		if got := store.ShouldSuppressProbe(next, "test", next.Groups[0].Upstreams[0], time.Now()); got != want {
			t.Fatalf("after hot reload ShouldSuppressProbe() = %v, want %v", got, want)
		}
	}

	next := clone(cfg)
	next.Health.SuppressOnRecentSuccess = false
	apply(next, false)
	next = clone(next)
	next.Health.SuppressOnRecentSuccess = true
	explicitOff := false
	next.Groups[0].Upstreams[0].Probe.SuppressOnRecentSuccess = &explicitOff
	apply(next, false)
	next = clone(next)
	explicitOn := true
	next.Groups[0].Upstreams[0].Probe.SuppressOnRecentSuccess = &explicitOn
	apply(next, true)

	changedIdentity := clone(next)
	changedIdentity.Groups[0].Upstreams[0].URL = "http://new-identity.invalid"
	store.Load(changedIdentity, Thresholds{FailThreshold: 2, RecoverThreshold: 2}, store)
	monitor.Update(changedIdentity)
	state := testState(t, store, changedIdentity, "line")
	if !state.LastQualifiedSuccessAt.IsZero() || !state.LastProbeAt.IsZero() || state.LastProbeOK {
		t.Fatalf("identity change inherited suppression evidence: %+v", state)
	}
	if store.ShouldSuppressProbe(changedIdentity, "test", changedIdentity.Groups[0].Upstreams[0], time.Now()) {
		t.Fatal("identity change suppressed its first probe")
	}
	if NewStore(next, Thresholds{FailThreshold: 2, RecoverThreshold: 2}).ShouldSuppressProbe(next, "test", next.Groups[0].Upstreams[0], time.Now()) {
		t.Fatal("new process inherited suppression evidence")
	}
}

func TestProbeSuppressionDoesNotBorrowPrimaryEvidenceForBackup(t *testing.T) {
	cfg := testConfig(
		UpstreamConfig{Name: "primary", URL: "http://primary.invalid", Priority: intPtr(10)},
		UpstreamConfig{Name: "backup", URL: "http://backup.invalid", Priority: intPtr(20)},
	)
	cfg.Health.SuppressOnRecentSuccess = true
	store := NewStore(cfg, Thresholds{FailThreshold: 2, RecoverThreshold: 2})
	store.RecordProbeResult("test", "primary", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	store.RecordQualifiedSuccess(cfg, "test", "primary")
	store.RecordProbeResult("test", "backup", ProbeResult{OK: true, Reach: true, Class: "healthy"}, false)
	if store.ShouldSuppressProbe(cfg, "test", cfg.Groups[0].Upstreams[1], time.Now()) {
		t.Fatal("backup line borrowed the primary line's successful request evidence")
	}
}

func TestProbeSuppressionConfigTriStateRoundTrip(t *testing.T) {
	cfg := testConfig(
		UpstreamConfig{Name: "inherit", URL: "http://inherit.invalid"},
		UpstreamConfig{Name: "on", URL: "http://on.invalid", Probe: ProbeConfig{SuppressOnRecentSuccess: boolPtr(true)}},
		UpstreamConfig{Name: "off", URL: "http://off.invalid", Probe: ProbeConfig{SuppressOnRecentSuccess: boolPtr(false)}},
	)
	cfg.Health.SuppressOnRecentSuccess = false
	encoded, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), "suppress_on_recent_success: false") {
		t.Fatalf("explicit false missing from YAML:\n%s", encoded)
	}
	parsed, err := Parse(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Health.SuppressOnRecentSuccess {
		t.Fatal("global switch default/round trip should be false")
	}
	lines := parsed.Groups[0].Upstreams
	if lines[0].Probe.SuppressOnRecentSuccess != nil || lines[1].Probe.SuppressOnRecentSuccess == nil || !*lines[1].Probe.SuppressOnRecentSuccess || lines[2].Probe.SuppressOnRecentSuccess == nil || *lines[2].Probe.SuppressOnRecentSuccess {
		t.Fatalf("line override tri-state was not preserved: %+v", lines)
	}
}

func TestProbeSuppressionRouteOverrideCRUDTriState(t *testing.T) {
	m, admin, _ := managerFixture(t)
	path := "/__linkgate/v1/groups/test/upstreams"
	expectCode(t, adminRequest(admin, "POST", path, `{"name":"added","url":"http://added.invalid","probe":{"suppress_on_recent_success":true}}`), 201)
	if value := m.SavedConfig().Group("test").Upstreams[1].Probe.SuppressOnRecentSuccess; value == nil || !*value {
		t.Fatalf("explicit true was not saved: %v", value)
	}
	expectCode(t, adminRequest(admin, "PUT", path, `{"name":"added","probe":{"suppress_on_recent_success":false}}`), 200)
	if value := m.SavedConfig().Group("test").Upstreams[1].Probe.SuppressOnRecentSuccess; value == nil || *value {
		t.Fatalf("explicit false was not preserved: %v", value)
	}
	expectCode(t, adminRequest(admin, "PUT", path, `{"name":"added","probe":{"suppress_on_recent_success":null}}`), 200)
	if value := m.SavedConfig().Group("test").Upstreams[1].Probe.SuppressOnRecentSuccess; value != nil {
		t.Fatalf("null did not restore inheritance: %v", *value)
	}
}

func TestTransferExportProjectsResolvedSuppressionSwitch(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "line", URL: "http://line.invalid"})
	cfg.Health.SuppressOnRecentSuccess = false
	cfg.Health.Probe.SuppressOnRecentSuccess = boolPtr(true)
	s := &transferService{}
	route := projectTransferRoute(cfg, cfg.Groups[0].Upstreams[0], transferKeep{Origins: true}, s, 0)
	if route.Probe.SuppressOnRecentSuccess == nil || !*route.Probe.SuppressOnRecentSuccess {
		t.Fatalf("global probe suppression was not projected: %+v", route.Probe)
	}
	up := cfg.Groups[0].Upstreams[0]
	up.Probe.SuppressOnRecentSuccess = boolPtr(false)
	route = projectTransferRoute(cfg, up, transferKeep{Origins: true}, &transferService{}, 0)
	if route.Probe.SuppressOnRecentSuccess == nil || *route.Probe.SuppressOnRecentSuccess {
		t.Fatalf("line explicit false was not projected: %+v", route.Probe)
	}
}

func TestHealthSuppressionSettingIsPatchableAndNextCycle(t *testing.T) {
	m, admin, _ := managerFixture(t)

	var response struct {
		Fields []SettingField `json:"fields"`
	}
	get := adminRequest(admin, "GET", "/__linkgate/v1/settings", "")
	expectCode(t, get, 200)
	if err := json.Unmarshal(get.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range response.Fields {
		if f.Path == "health.suppress_on_recent_success" {
			found = true
			if f.Effect != "next_cycle" {
				t.Fatalf("setting effect = %q, want next_cycle", f.Effect)
			}
		}
	}
	if !found {
		t.Fatal("global suppression setting missing from settings API")
	}
	put := adminRequest(admin, "PUT", "/__linkgate/v1/settings", `{"health":{"suppress_on_recent_success":true}}`)
	expectCode(t, put, 200)
	if !m.cfg.Health.SuppressOnRecentSuccess {
		t.Fatal("settings patch was not applied")
	}
}
