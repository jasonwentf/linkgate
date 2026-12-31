package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func segmentationFixture(t *testing.T, mode, strip string) (*Engine, *AdminServer, <-chan pathCapture) {
	t.Helper()
	up, hits := captureUpstreamPath(t)
	cfg := testConfig(UpstreamConfig{Name: "line", URL: up.URL})
	cfg.DataDir = t.TempDir()
	cfg.Groups[0].PathMode, cfg.Groups[0].StripPrefix = mode, strip
	engine, store, events := testEngine(t, cfg)
	admin := NewAdminServer(cfg, engine, store, events, "", testLogger())
	return engine, admin, hits
}

// Ambiguous raw targets are refused before selection in segments mode, while
// fully escaped paths remain accepted and legacy behavior is unchanged.
func TestPathModeRejectsAmbiguousRawTargets(t *testing.T) {
	for _, tc := range []struct {
		name, target string
		markers      []string
	}{
		{"rawpath-fallback-nonascii", "/v1%2Fx/中", []string{"/v1%2Fx", "中", "x/"}},
		{"bare-hash-query", "/ok?q=hidden#secretpart", []string{"hidden", "secretpart", "#"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, admin, hits := segmentationFixture(t, pathModeSegments, "/v1")
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			request.Header.Set("User-Agent", outcomeUA)
			if tc.name == "rawpath-fallback-nonascii" {
				if request.URL.RawPath == "" || request.URL.RawPath == request.URL.EscapedPath() {
					t.Fatalf("fixture did not trigger RawPath fallback: %+v", request.URL)
				}
			} else if !strings.Contains(request.URL.RawQuery, "#") {
				t.Fatalf("fixture query did not preserve bare #: %+v", request.URL)
			}
			recorder := httptest.NewRecorder()
			engine.Handler("test").ServeHTTP(recorder, request)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("ambiguous raw target = %d %q, want 400", recorder.Code, recorder.Body.String())
			}
			if len(hits) != 0 {
				t.Fatal("rejected raw target reached an upstream")
			}
			stats, statsJSON := outcomeStats(t, admin)
			if stats.Total != 1 || stats.Failed != 1 || stats.Success != 0 || stats.Canceled != 0 || len(stats.UALines) != 1 {
				t.Fatalf("raw target rejection stats = %+v", stats)
			}
			row := stats.UALines[0]
			if row.Line != "" || row.UA != "curl" || row.Count != 1 || row.Failed != 1 ||
				row.Outcomes != (requestOutcomeCounts{LocalRejected: 1}) {
				t.Fatalf("raw target rejection row = %+v", row)
			}
			all, eventsJSON := outcomeEvents(t, admin)
			terminal := terminalOutcomeEvents(all)
			if len(terminal) != 1 || terminal[0].Kind != "request" || terminal[0].Outcome != outcomeLocalRejected || terminal[0].Status != http.StatusBadRequest {
				t.Fatalf("raw target rejection events = %+v", terminal)
			}
			for _, output := range []string{recorder.Body.String(), eventsJSON} {
				for _, marker := range tc.markers {
					if strings.Contains(output, marker) {
						t.Fatalf("request input leaked (%q): %s", marker, output)
					}
				}
			}
			assertOutcomePrivate(t, statsJSON, eventsJSON, recorder.Body.String())
		})
	}
}

func TestPathModeLegacyAndLegalEscapesRemainAccepted(t *testing.T) {
	for _, tc := range []struct {
		name, mode, strip, target string
		wantPath                  string
	}{
		{"legacy-rawpath", "", "/v1", "/v1%2Fx/中", ""},
		{"legacy-bare-hash", "legacy", "/v1", "/ok?q=hidden#secretpart", ""},
		{"segments-fully-escaped", pathModeSegments, "", "/v1%2Fx/%E4%B8%AD", "/v1%2Fx/%E4%B8%AD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine, _, hits := segmentationFixture(t, tc.mode, tc.strip)
			request := httptest.NewRequest(http.MethodGet, tc.target, nil)
			recorder := httptest.NewRecorder()
			engine.Handler("test").ServeHTTP(recorder, request)
			if recorder.Code != http.StatusNoContent {
				t.Fatalf("accepted target = %d %q", recorder.Code, recorder.Body.String())
			}
			select {
			case got := <-hits:
				if tc.wantPath != "" && got.uri != tc.wantPath {
					t.Fatalf("escaped target = %+v, want raw %q", got, tc.wantPath)
				}
			default:
				t.Fatal("accepted target did not reach upstream")
			}
		})
	}
}

func TestPathModePreviewWarnsOnPathIdentityChange(t *testing.T) {
	base := func(mode, strip string) *Config {
		cfg := testConfig(UpstreamConfig{Name: "line", URL: "https://stable.invalid", TLSInsecureSkipVerify: true, TLSCAFile: "/missing/ca.pem"})
		cfg.Groups[0].PathMode, cfg.Groups[0].StripPrefix = mode, strip
		return cfg
	}
	for _, tc := range []struct {
		name              string
		oldMode, oldStrip string
		newMode, newStrip string
		wantWarning       bool
	}{
		{"mode-legacy-to-segments", "", "/v1", pathModeSegments, "/v1", true},
		{"mode-segments-to-legacy", pathModeSegments, "/v1", "", "/v1", true},
		{"strict-strip-change", pathModeSegments, "/v1", pathModeSegments, "/v2", true},
		{"strict-strip-trailing-slash-same", pathModeSegments, "/v1/", pathModeSegments, "/v1", false},
		{"legacy-strip-not-identity", "", "/v1", "legacy", "/v2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old, next := base(tc.oldMode, tc.oldStrip), base(tc.newMode, tc.newStrip)
			got := previewDiff(old, next, `"tag"`, nil).NewTLSSkipVerify
			if (len(got) != 0) != tc.wantWarning {
				t.Fatalf("warning = %+v, want warning=%t", got, tc.wantWarning)
			}
			if tc.wantWarning && (len(got) != 1 || got[0] != (previewRouteRef{"test", "line"})) {
				t.Fatalf("warning = %+v", got)
			}
		})
	}
}

func TestPathModePreviewPathChangeDoesNotReadCA(t *testing.T) {
	m, a, cfg := managerFixture(t)
	_ = m
	expectCode(t, adminRequest(a, "PUT", revisionAPI+"/groups/test/upstreams",
		`{"name":"primary","url":"https://stable.invalid","tls_insecure_skip_verify":true}`), 200)
	expectCode(t, adminRequest(a, "PUT", revisionAPI+"/groups",
		`{"name":"test","path_mode":"segments","strip_prefix":"/v1"}`), 200)
	base := getRevisionSnapshot(t, a)
	candidate, err := Parse([]byte(base.YAML))
	if err != nil {
		t.Fatal(err)
	}
	missingCA := filepath.Join(cfg.DataDir, "no-local-ca.pem")
	group := candidate.Group("test")
	group.StripPrefix = "/v2"
	group.Upstreams[0].TLSCAFile = missingCA
	raw, err := candidate.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]string{"yaml": string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	preview := configAPIRequest(a, "POST", revisionAPI+"/config/preview", string(encoded), "application/json; charset=utf-8", base.Revision)
	expectCode(t, preview, http.StatusOK)
	var out configPreview
	if err := json.Unmarshal(preview.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.NewTLSSkipVerify, []previewRouteRef{{"test", "primary"}}) ||
		strings.Contains(preview.Body.String(), missingCA) {
		t.Fatalf("preview warning/path handling = %s", preview.Body.String())
	}
}
