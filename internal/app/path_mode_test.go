package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type pathCapture struct{ uri, path, rawPath, query string }

func captureUpstreamPath(t *testing.T) (*httptest.Server, <-chan pathCapture) {
	t.Helper()
	hits := make(chan pathCapture, 4)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case hits <- pathCapture{r.RequestURI, r.URL.Path, r.URL.RawPath, r.URL.RawQuery}:
		default:
			t.Error("unexpected extra upstream request")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(up.Close)
	return up, hits
}

func requirePathCapture(t *testing.T, hits <-chan pathCapture, want pathCapture) {
	t.Helper()
	select {
	case got := <-hits:
		if got != want {
			t.Fatalf("upstream received %+v, want %+v", got, want)
		}
	default:
		t.Fatal("nothing reached the upstream")
	}
	if len(hits) != 0 {
		t.Fatal("upstream received more than one request")
	}
}

func getPathTest(t *testing.T, client *http.Client, target string) {
	t.Helper()
	resp, err := client.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("forward status = %d", resp.StatusCode)
	}
}

func TestPathModeForwarding(t *testing.T) {
	for _, tc := range []struct {
		name, base, strip, client, kind string
		legacy, segments                pathCapture
	}{
		{"plain", "", "", "/models", "", pathCapture{"/models", "/models", "", ""}, pathCapture{"/models", "/models", "", ""}},
		{"no dedup cf", "/v1/", "", "/v1/models", "cf", pathCapture{"/v1/v1/models", "/v1/v1/models", "", ""}, pathCapture{"/v1/v1/models", "/v1/v1/models", "", ""}},
		{"no dedup frp", "/v1", "", "/v1/models", "frp", pathCapture{"/v1/v1/models", "/v1/v1/models", "", ""}, pathCapture{"/v1/v1/models", "/v1/v1/models", "", ""}},
		{"full prefix", "/v1", "/v1/", "/v1/models", "", pathCapture{"/v1/models", "/v1/models", "", ""}, pathCapture{"/v1/models", "/v1/models", "", ""}},
		{"prefix only", "/base/", "/v1", "/v1", "", pathCapture{"/base/", "/base/", "", ""}, pathCapture{"/base/", "/base/", "", ""}},
		{"prefix collision", "", "/v1", "/v10/models", "", pathCapture{"/0/models", "/0/models", "", ""}, pathCapture{"/v10/models", "/v10/models", "", ""}},
		{"encoded base and client slash", "/base%2F", "", "/models/a%2fb?k=a%2Fb&k=c+d", "", pathCapture{"/base/models/a/b?k=a%2Fb&k=c+d", "/base/models/a/b", "", "k=a%2Fb&k=c+d"}, pathCapture{"/base%2F/models/a%2fb?k=a%2Fb&k=c+d", "/base//models/a/b", "/base%2F/models/a%2fb", "k=a%2Fb&k=c+d"}},
		{"encoded slash is not a boundary", "", "/v1", "/v1%2Fmodels/a", "", pathCapture{"/models/a", "/models/a", "", ""}, pathCapture{"/v1%2Fmodels/a", "/v1/models/a", "/v1%2Fmodels/a", ""}},
		{"strip encoded segment only", "/base", "/v1/a%2Fb", "/%761/a%2fb/a%2Fb", "", pathCapture{"/base/v1/a/b/a/b", "/base/v1/a/b/a/b", "", ""}, pathCapture{"/base/a%2Fb", "/base/a/b", "/base/a%2Fb", ""}},
		{"no path cleaning", "/base//", "/api", "/api//a/../b?", "", pathCapture{"/base///a/../b", "/base///a/../b", "", ""}, pathCapture{"/base///a/../b?", "/base///a/../b", "", ""}},
		{"only client query in legacy", "/v1?base=synthetic", "", "/models?k=client", "", pathCapture{"/v1/models?k=client", "/v1/models", "", "k=client"}, pathCapture{}},
	} {
		for _, mode := range []string{"", "legacy", pathModeSegments} {
			t.Run(fmt.Sprintf("%s/%q", tc.name, mode), func(t *testing.T) {
				if mode == pathModeSegments && tc.segments.uri == "" {
					return // strict rejection is covered by the config/CRUD tests
				}
				up, hits := captureUpstreamPath(t)
				cfg := testConfig(UpstreamConfig{Name: "line", Kind: tc.kind, URL: up.URL + tc.base})
				cfg.Groups[0].PathMode, cfg.Groups[0].StripPrefix = mode, tc.strip
				e, _, _ := testEngine(t, cfg)
				front := httptest.NewServer(e.Handler("test"))
				defer front.Close()
				want := tc.legacy
				if mode == pathModeSegments {
					want = tc.segments
				}
				getPathTest(t, front.Client(), front.URL+tc.client)
				requirePathCapture(t, hits, want)
			})
		}
	}
}

func TestPathModeProbe(t *testing.T) {
	up, hits := captureUpstreamPath(t)
	for _, tc := range []struct {
		mode string
		want pathCapture
	}{
		{"", pathCapture{"/base/a/b/v1/health%252Fready", "/base/a/b/v1/health%2Fready", "", ""}},
		{pathModeSegments, pathCapture{"/base/a%2Fb/v1/health%2Fready", "/base/a/b/v1/health/ready", "/base/a%2Fb/v1/health%2Fready", ""}},
	} {
		line := UpstreamConfig{Name: "line", URL: up.URL + "/base/a%2Fb/", Probe: ProbeConfig{Path: "v1/health%2Fready", Type: "http"}}
		cfg := testConfig(line)
		cfg.Groups[0].PathMode, cfg.Groups[0].StripPrefix = tc.mode, "/v1"
		_, store, events := testEngine(t, cfg)
		monitor := NewHealthMonitor(cfg, store, events, testLogger())
		if got := monitor.ProbeNowResult("test", "line"); got.HTTPStatus != http.StatusNoContent || !got.OK {
			t.Fatalf("probe %q = %+v", tc.mode, got)
		}
		requirePathCapture(t, hits, tc.want)
	}
}

func TestPathModeValidation(t *testing.T) {
	for _, tc := range []struct {
		name, mode, base, strip, probe, want string
	}{
		{"unknown mode", "strict", "", "", "", "path_mode"},
		{"userinfo", pathModeSegments, "", "", "", "userinfo"},
		{"base query", pathModeSegments, "?base=synthetic-marker", "", "", "query"},
		{"empty base query", pathModeSegments, "?", "", "", "query"},
		{"fragment", pathModeSegments, "#synthetic-marker", "", "", "fragment"},
		{"empty fragment", pathModeSegments, "#", "", "", "fragment"},
		{"invalid raw URL path", pathModeSegments, "/a b%2Fc", "", "", "百分号编码"},
		{"strip missing slash", pathModeSegments, "", "api", "", "strip_prefix"},
		{"strip invalid escape", pathModeSegments, "", "/api%zz", "", "strip_prefix"},
		{"probe query", pathModeSegments, "", "", "/health?q=synthetic-marker", "探测路径"},
		{"legacy unchanged", "legacy", "?base=synthetic-marker#ok", "api", "/health?ok", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := "http://127.0.0.1:1" + tc.base
			if tc.name == "userinfo" {
				target = "http://synthetic-marker@127.0.0.1:1"
			}
			cfg := testConfig(UpstreamConfig{Name: "line", URL: target, Probe: ProbeConfig{Type: "http", Path: tc.probe}})
			cfg.Groups[0].PathMode, cfg.Groups[0].StripPrefix = tc.mode, tc.strip
			raw, err := cfg.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			_, err = Parse(raw)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "synthetic-marker") {
				t.Fatalf("validation = %v, want %q without value echo", err, tc.want)
			}
		})
	}
}

func TestPathModeCRUDAndFrozenGeneration(t *testing.T) {
	m, admin, _ := managerFixture(t)
	up, hits := captureUpstreamPath(t)
	addr := freeAddress(t)
	const groups = "/__linkgate/v1/groups"
	const upstreams = groups + "/path-test/upstreams"
	const service = "path-test"
	expectCode(t, adminRequest(admin, http.MethodPost, groups, fmt.Sprintf(`{"name":"path-test","listen":%q,"strip_prefix":"/v1","path_mode":"segments","upstreams":[{"name":"line","url":%q}]}`, addr, up.URL+"/base/a%2Fb")), http.StatusCreated)
	expectCode(t, adminRequest(admin, http.MethodPut, groups, `{"name":"path-test","comment":"preserve mode"}`), http.StatusOK)
	group := m.cfg.Group(service)
	if group.PathMode != pathModeSegments {
		t.Fatal("omitted path_mode was not preserved by PUT")
	}
	read := adminRequest(admin, http.MethodGet, "/__linkgate/v1/config", "")
	var view struct{ Groups []GroupConfig }
	if err := json.Unmarshal(read.Body.Bytes(), &view); read.Code != http.StatusOK || err != nil || len(view.Groups) != 2 || view.Groups[1].PathMode != pathModeSegments {
		t.Fatalf("config did not expose path_mode: %v, HTTP %d", err, read.Code)
	}
	raw, err := os.ReadFile(m.path)
	if err != nil || !strings.Contains(string(raw), "path_mode: segments") {
		t.Fatalf("path_mode not persisted: %v", err)
	}
	for _, value := range []string{`null`, `false`, `"unknown"`} {
		expectCode(t, adminRequest(admin, http.MethodPut, groups, `{"name":"path-test","path_mode":`+value+`}`), http.StatusBadRequest)
	}
	bad := adminRequest(admin, http.MethodPut, upstreams, fmt.Sprintf(`{"name":"line","url":%q}`, up.URL+"?synthetic-marker"))
	expectCode(t, bad, http.StatusBadRequest)
	if strings.Contains(bad.Body.String(), "synthetic-marker") || m.cfg.Group(service) != group {
		t.Fatal("invalid upstream leaked input or replaced the snapshot")
	}

	lineState := func() UpstreamState {
		for _, group := range m.store.Snapshot(m.cfg) {
			if group.Name == service && len(group.Upstreams) == 1 {
				return group.Upstreams[0]
			}
		}
		t.Fatal("missing synthetic route")
		return UpstreamState{}
	}
	waitForSuccess := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for lineState().RequestsOK == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if n := lineState().RequestsOK; n != 1 {
			t.Fatalf("route successes = %d, want 1", n)
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
	getPathTest(t, client, "http://"+addr+"/v10/c%2Fd")
	requirePathCapture(t, hits, pathCapture{"/base/a%2Fb/v10/c%2Fd", "/base/a/b/v10/c/d", "/base/a%2Fb/v10/c%2Fd", ""})
	waitForSuccess()

	// Freeze the request in body buffering, then change the mode by HTTP CRUD.
	unblock := make(chan struct{})
	body := &inflightTestBody{entered: make(chan struct{}), unblock: unblock}
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v10/c%2Fd", body)
	finished := make(chan struct{})
	release := func() {
		select {
		case <-unblock:
		default:
			close(unblock)
		}
	}
	defer release()
	go func() {
		defer close(finished)
		m.engine.Handler(service).ServeHTTP(recorder, req)
	}()
	waitSignal(t, body.entered)
	expectCode(t, adminRequest(admin, http.MethodPut, groups, `{"name":"path-test","path_mode":"legacy"}`), http.StatusOK)
	if next := lineState(); next.RequestsOK != 0 || next.Status != StatusUnknown {
		t.Fatal("mode change inherited old route evidence")
	}
	getPathTest(t, client, "http://"+addr+"/v10/c%2Fd")
	requirePathCapture(t, hits, pathCapture{"/base/a/b0/c/d", "/base/a/b0/c/d", "", ""})
	release()
	waitSignal(t, finished)
	expectCode(t, recorder, http.StatusNoContent)
	requirePathCapture(t, hits, pathCapture{"/base/a%2Fb/v10/c%2Fd", "/base/a/b/v10/c/d", "/base/a%2Fb/v10/c%2Fd", ""})

	expectCode(t, adminRequest(admin, http.MethodPut, groups, `{"name":"path-test","path_mode":""}`), http.StatusOK)
	if next := lineState(); next.RequestsOK != 1 {
		t.Fatal("default alias reset legacy route evidence or counted old-generation completion")
	}
	expectCode(t, adminRequest(admin, http.MethodDelete, groups, `{"name":"path-test"}`), http.StatusOK)
	if m.cfg.Group(service) != nil {
		t.Fatal("group not deleted")
	}
}
