package app

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAdvancedSettingsPatchPreservesBaselineAndReadsBack(t *testing.T) {
	m, a, _ := managerFixture(t)
	path := revisionAPI + "/settings"
	// A local-only path is visible, but it must survive unrelated form writes.
	const spillDir = "local-spill-fixture"
	if err := m.Mutate(func(cfg *Config) error {
		cfg.Buffer.TempDir = spillDir
		cfg.Groups[0].AddHeaders = map[string]string{"X-Fixture-Secret": "opaque-fixture-value"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type response struct {
		Settings        Settings       `json:"settings"`
		ActiveSettings  Settings       `json:"active_settings"`
		Fields          []SettingField `json:"fields"`
		RestartRequired map[string]any `json:"restart_required"`
		PendingRestart  []string       `json:"pending_restart"`
		Revision        string         `json:"revision"`
	}
	read := func() response {
		t.Helper()
		w := adminRequest(a, http.MethodGet, path, "")
		expectCode(t, w, http.StatusOK)
		var got response
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Revision == "" || got.Revision != w.Header().Get("ETag") || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("missing revision or no-store")
		}
		if got.RestartRequired == nil || got.PendingRestart == nil || strings.Contains(w.Body.String(), "opaque-fixture-value") {
			t.Fatal("legacy response fields missing or route credential leaked into settings")
		}
		return got
	}
	initial := read()
	fields := make(map[string]SettingField)
	for _, f := range initial.Fields {
		fields[f.Path] = f
	}
	for _, f := range []string{"version", "admin.disabled", "buffer.temp_dir"} {
		if !fields[f].ReadOnly {
			t.Errorf("%s is not advertised as read-only", f)
		}
	}
	for _, f := range []string{"buffer.max_request_bytes", "buffer.spill_threshold", "buffer.global_max_concurrent", "buffer.read_idle_timeout", "http.max_idle_conns_per_host", "http.disable_compression"} {
		if fields[f].ReadOnly || fields[f].Effect != "hot" {
			t.Errorf("%s is not advertised as hot/writable: %+v", f, fields[f])
		}
	}
	if initial.Settings.Version != 1 || initial.Settings.Admin.Disabled || initial.Settings.Buffer.TempDir != spillDir || !compressionDisabled(HTTPConfig(initial.Settings.HTTP)) {
		t.Fatal("initial settings read omitted defaults or read-only data")
	}

	patch := `{"buffer":{"max_request_bytes":131072,"spill_threshold":32768,"global_max_concurrent":7,"read_idle_timeout":"45s"},"http":{"max_idle_conns_per_host":13,"disable_compression":false}}`
	expectCode(t, adminRequest(a, http.MethodPut, path, patch), http.StatusPreconditionRequired)
	w := configAPIRequest(a, http.MethodPut, path, patch, "application/json", initial.Revision)
	expectCode(t, w, http.StatusOK)
	var receipt struct {
		OK       bool   `json:"ok"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || !receipt.OK || receipt.Revision == "" || receipt.Revision == initial.Revision {
		t.Fatalf("bad commit receipt: %s", w.Body.String())
	}
	updated := read()
	want := initial.Settings
	want.Buffer.MaxRequestBytes, want.Buffer.SpillThreshold = 131072, 32768
	want.Buffer.GlobalMaxConcurrent, want.Buffer.ReadIdleTimeout = 7, Duration{45 * time.Second}
	want.HTTP.MaxIdleConnsPerHost, want.HTTP.DisableCompression = 13, boolPtr(false)
	if !reflect.DeepEqual(updated.Settings, want) || !reflect.DeepEqual(updated.ActiveSettings, want) || updated.Revision != receipt.Revision || len(updated.PendingRestart) != 0 {
		t.Fatal("settings patch did not hot-apply exactly the supplied fields")
	}
	if limit := m.engine.inflightSnapshot().GlobalLimit; limit != 7 {
		t.Fatalf("global limiter = %d, want 7", limit)
	}
	if m.saved.Group("test").AddHeaders["X-Fixture-Secret"] != "opaque-fixture-value" {
		t.Fatal("settings patch modified a route credential")
	}
	expectCode(t, configAPIRequest(a, http.MethodPut, path, patch, "application/json", initial.Revision), http.StatusPreconditionFailed)

	// Zero-valued valid resets must use their existing YAML defaults, not
	// affect a sibling explicit false or another capacity value.
	expectCode(t, configAPIRequest(a, http.MethodPut, path, `{"buffer":{"read_idle_timeout":"0s"},"http":{"max_idle_conns_per_host":0}}`, "application/json", updated.Revision), http.StatusOK)
	want.Buffer.ReadIdleTimeout = Default().Buffer.ReadIdleTimeout
	want.HTTP.MaxIdleConnsPerHost = Default().HTTP.MaxIdleConnsPerHost
	if reset := read(); !reflect.DeepEqual(reset.Settings, want) {
		t.Fatal("reset changed unrelated settings or did not apply defaults")
	}
}

func TestAdvancedSettingsRejectReadOnlyPathsAndInvalidPatchAtomically(t *testing.T) {
	m, a, _ := managerFixture(t)
	path := revisionAPI + "/settings"
	base := getRevisionSnapshot(t, a)
	for _, body := range []string{
		`{"version":1,"log":{"level":"warn"}}`,
		`{"admin":{"disabled":false},"log":{"level":"warn"}}`,
		`{"buffer":{"temp_dir":""},"log":{"level":"warn"}}`,
		`{"buffer":{"global_max_concurrent":0}}`,
		`{"buffer":{"max_request_bytes":-1}}`,
		`{"buffer":{"spill_threshold":0}}`,
		`{"buffer":{"max_request_bytes":1}}`,
		`{"buffer":{"read_idle_timeout":null}}`,
		`{"http":{"max_idle_conns_per_host":-1}}`,
		`{"http":{"disable_compression":null}}`,
		`{"health":{"probe":{"timeout":null}}}`,
	} {
		expectCode(t, configAPIRequest(a, http.MethodPut, path, body, "application/json", base.Revision), http.StatusBadRequest)
	}
	if current := getRevisionSnapshot(t, a); current.Revision != base.Revision || current.YAML != base.YAML || readRevisionFile(t, m.path) != base.YAML {
		t.Fatal("rejected patch affected saved or runtime configuration")
	}
}

func TestAdvancedSettingsProbeOverrideInheritVersusFalse(t *testing.T) {
	m, a, _ := managerFixture(t)
	path := revisionAPI + "/settings"
	put := func(body string, status int) {
		t.Helper()
		base := getRevisionSnapshot(t, a)
		expectCode(t, configAPIRequest(a, http.MethodPut, path, body, "application/json", base.Revision), status)
	}
	// Existing clients can still use a headerless PUT for prior writable values.
	expectCode(t, adminRequest(a, http.MethodPut, path, `{"health":{"suppress_on_recent_success":true,"probe":{"suppress_on_recent_success":false,"path":"/ready"}}}`), http.StatusOK)
	if flag := m.saved.Health.Probe.SuppressOnRecentSuccess; flag == nil || *flag {
		t.Fatal("false was not stored as an explicit override")
	}
	put(`{"health":{"probe":{"timeout":"2s"}}}`, http.StatusOK)
	if flag := m.saved.Health.Probe.SuppressOnRecentSuccess; flag == nil || *flag {
		t.Fatal("omitting the flag did not preserve false")
	}
	reset := `{"health":{"probe":{"suppress_on_recent_success":null}}}`
	expectCode(t, adminRequest(a, http.MethodPut, path, reset), http.StatusPreconditionRequired)
	put(reset, http.StatusOK)
	saved, err := Parse([]byte(readRevisionFile(t, m.path)))
	if err != nil {
		t.Fatal(err)
	}
	if p := saved.Health.Probe; p.SuppressOnRecentSuccess != nil || !saved.Health.SuppressOnRecentSuccess || p.Path != "/ready" || p.Timeout.Duration != 2*time.Second {
		t.Fatal("explicit inheritance was not persisted, or changed a sibling field")
	}
	if flag := m.cfg.Health.Probe.SuppressOnRecentSuccess; flag != nil {
		t.Fatal("runtime still has the prior explicit value")
	}
}
