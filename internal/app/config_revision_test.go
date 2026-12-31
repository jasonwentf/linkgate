package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const revisionAPI = "/__linkgate/v1"

func getRevisionSnapshot(t *testing.T, a *AdminServer) configSnapshot {
	t.Helper()
	w := adminRequest(a, http.MethodGet, revisionAPI+"/config", "")
	expectCode(t, w, http.StatusOK)
	var got configSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Revision) < 3 || got.Revision[0] != '"' || got.Revision[len(got.Revision)-1] != '"' || got.Revision != w.Header().Get("ETag") || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("invalid snapshot revision or cache header: %q %v", got.Revision, w.Header())
	}
	return got
}

func readRevisionFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeRevisionFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigRevisionStaleDraftPreservesLiveService(t *testing.T) {
	for _, tc := range []string{"identical-old-draft", "edited-old-draft"} {
		t.Run(tc, func(t *testing.T) {
			m, a, cfg := managerFixture(t)
			initial := getRevisionSnapshot(t, a)
			if initial.YAML != readRevisionFile(t, m.path) || len(initial.Groups) != 1 || initial.Groups[0].Name != "test" {
				t.Fatal("initial YAML and groups diverge")
			}
			expectCode(t, adminRequest(a, "PUT", revisionAPI+"/settings", fmt.Sprintf(`{"admin":{"listen":%q}}`, freeAddress(t))), 200)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "synthetic-route") }))
			defer upstream.Close()
			addr := freeAddress(t)
			expectCode(t, adminRequest(a, "POST", revisionAPI+"/groups", fmt.Sprintf(`{"name":"added","listen":%q,"upstreams":[{"name":"line","url":%q}]}`, addr, upstream.URL)), 201)
			latest := getRevisionSnapshot(t, a)
			if latest.Revision == initial.Revision || latest.YAML != readRevisionFile(t, m.path) || latest.Groups[1].Name != "added" {
				t.Fatal("added service did not publish a coherent generation")
			}
			backup := readRevisionFile(t, m.path+".bak")
			pending := m.PendingRestart()
			if !reflect.DeepEqual(pending, []string{"admin.listen"}) {
				t.Fatalf("missing staged listener: %v", pending)
			}
			draft := initial.YAML
			if tc == "edited-old-draft" {
				draft = strings.Replace(draft, "level: info", "level: debug", 1)
			}
			for _, req := range []struct {
				method, path, body, tag string
				code                    int
			}{
				{"PUT", "/config", draft, "", 428}, {"POST", "/config", draft, "", 428},
				{"PUT", "/config", draft, initial.Revision, 412}, {"POST", "/config", draft, initial.Revision, 412},
				{"PUT", "/ui/order", `{"service_order":["test"]}`, "", 428},
				{"PUT", "/ui/order", `{"service_order":["test"]}`, initial.Revision, 412},
				{"PUT", "/config", draft, "*", 412}, {"PUT", "/config", draft, "W/" + latest.Revision, 412},
			} {
				expectCode(t, configAPIRequest(a, req.method, revisionAPI+req.path, req.body, "", req.tag), req.code)
			}
			if getRevisionSnapshot(t, a).Revision != latest.Revision || readRevisionFile(t, m.path) != latest.YAML || readRevisionFile(t, m.path+".bak") != backup || !reflect.DeepEqual(m.PendingRestart(), pending) {
				t.Fatal("rejected draft changed the accepted configuration, files or pending restart")
			}
			assertPort(t, cfg.Admin.Listen, true)
			checkTraffic := func() {
				t.Helper()
				resp, err := http.Get("http://" + addr + "/synthetic")
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				b, err := io.ReadAll(resp.Body)
				if resp.StatusCode != 200 || err != nil || string(b) != "synthetic-route" {
					t.Fatalf("added service forwarding: %d %q %v", resp.StatusCode, b, err)
				}
			}
			checkTraffic()
			fresh := latest.YAML + "\n# reviewed on the new baseline\n"
			expectCode(t, configAPIRequest(a, "PUT", revisionAPI+"/config", fresh, "application/yaml", latest.Revision), 200)
			if s := getRevisionSnapshot(t, a); s.Revision == latest.Revision || s.YAML != fresh || s.Groups[1].Name != "added" || readRevisionFile(t, m.path+".bak") != latest.YAML || !reflect.DeepEqual(m.PendingRestart(), pending) {
				t.Fatal("fresh save did not preserve live service or pending restart")
			}
			checkTraffic()
		})
	}
}

func TestConfigRevisionStatusKeepsListAtItsOwnRevision(t *testing.T) {
	_, a, _ := managerFixture(t)
	readStatus := func() (string, []GroupState) {
		t.Helper()
		w := adminRequest(a, "GET", revisionAPI+"/status", "")
		expectCode(t, w, 200)
		var s struct {
			Revision string       `json:"revision"`
			Groups   []GroupState `json:"groups"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
			t.Fatal(err)
		}
		if s.Revision != getRevisionSnapshot(t, a).Revision {
			t.Fatal("status and config differ on the current revision")
		}
		return s.Revision, s.Groups
	}
	initial, list := readStatus()
	if len(list) != 1 || list[0].Name != "test" {
		t.Fatalf("initial status: %+v", list)
	}
	expectCode(t, adminRequest(a, "POST", revisionAPI+"/groups", fmt.Sprintf(`{"name":"added","listen":%q}`, freeAddress(t))), 201)
	next, list := readStatus()
	if next == initial || len(list) != 2 || list[1].Name != "added" {
		t.Fatalf("status did not publish the new group and revision together: %q %+v", next, list)
	}
	expectCode(t, configAPIRequest(a, "PUT", revisionAPI+"/ui/order", `{"service_order":["test"]}`, "application/json", initial), 412)
}

func TestConfigRevisionConcurrentWriters(t *testing.T) {
	m, a, _ := managerFixture(t)
	initial := getRevisionSnapshot(t, a)
	results := make(chan int, 2)
	start := make(chan struct{})
	for _, marker := range []string{"writer A", "writer B"} {
		go func() {
			<-start
			w := configAPIRequest(a, "PUT", revisionAPI+"/config", initial.YAML+"\n# "+marker+"\n", "application/yaml", initial.Revision)
			results <- w.Code
		}()
	}
	close(start)
	status := map[int]int{}
	status[<-results]++
	status[<-results]++
	if status[200] != 1 || status[412] != 1 {
		t.Fatalf("conditional writers: %v", status)
	}
	latest := getRevisionSnapshot(t, a)
	if latest.Revision == initial.Revision || latest.YAML != readRevisionFile(t, m.path) || readRevisionFile(t, m.path+".bak") != initial.YAML {
		t.Fatal("concurrent writer overwrote accepted config or backup")
	}
	var duplicate = httptest.NewRequest(http.MethodPut, revisionAPI+"/config", strings.NewReader(latest.YAML))
	duplicate.Header.Set("X-Linkgate-Token", a.Token())
	duplicate.Header.Add("If-Match", latest.Revision)
	duplicate.Header.Add("If-Match", latest.Revision)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, duplicate)
	expectCode(t, w, 412)
}

func TestConfigRevisionExternalChangeRequiresExplicitReload(t *testing.T) {
	m, a, _ := managerFixture(t)
	initial := getRevisionSnapshot(t, a)
	writeRevisionFile(t, m.path+".bak", "previous backup")
	external := strings.Replace(initial.YAML, "level: info", "level: warn", 1) + "\n# external draft\n"
	writeRevisionFile(t, m.path, external)
	if s := getRevisionSnapshot(t, a); !reflect.DeepEqual(s, initial) {
		t.Fatal("GET mixed external YAML with the accepted generation")
	}
	expectCode(t, configAPIRequest(a, "PUT", revisionAPI+"/config", initial.YAML, "", initial.Revision), 412)
	expectCode(t, adminRequest(a, "PUT", revisionAPI+"/settings", `{"log":{"level":"debug"}}`), 412)
	expectCode(t, configAPIRequest(a, "PUT", revisionAPI+"/ui/order", `{"service_order":["test"]}`, "", initial.Revision), 412)
	if readRevisionFile(t, m.path) != external || readRevisionFile(t, m.path+".bak") != "previous backup" || m.cfg.Log.Level != "info" {
		t.Fatal("a write clobbered the external draft, backup or runtime")
	}
	expectCode(t, adminRequest(a, "POST", revisionAPI+"/reload", ""), 200)
	accepted := getRevisionSnapshot(t, a)
	if accepted.YAML != external || accepted.Revision == initial.Revision || m.cfg.Log.Level != "warn" || readRevisionFile(t, m.path+".bak") != "previous backup" {
		t.Fatal("external reload did not publish a new accepted generation")
	}
	if err := restoreConfigFile(m.path, []byte(initial.YAML), []byte("invalid older draft")); err == nil || apiErrorStatus(err) != 412 {
		t.Fatalf("restore should refuse newer external bytes: %v", err)
	}
	// Force an external edit after the writer's first check and before preflight.
	lateEdit := external + "# next external edit\n"
	err := m.Mutate(func(c *Config) error {
		writeRevisionFile(t, m.path, lateEdit)
		c.Log.Level = "debug"
		return nil
	})
	if apiErrorStatus(err) != 412 || readRevisionFile(t, m.path) != lateEdit || readRevisionFile(t, m.path+".bak") != "previous backup" || getRevisionSnapshot(t, a).Revision != accepted.Revision {
		t.Fatalf("late external edit was not protected: %v", err)
	}
}

func TestConfigRevisionRestartAndStartupReadMismatch(t *testing.T) {
	m, a, _ := managerFixture(t)
	initial := getRevisionSnapshot(t, a)
	loaded, err := Load(m.path)
	if err != nil {
		t.Fatal(err)
	}
	restarted, err := NewConfigManager(m.path, loaded, m.engine, m.store, m.monitor, m.events, testLogger())
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err := restarted.saveAtRevision([]byte(initial.YAML), initial.Revision); apiErrorStatus(err) != 412 {
		t.Fatalf("previous process revision was not rejected: %v", err)
	}
	writeRevisionFile(t, m.path, initial.YAML+"\n# appeared after startup Load\n")
	if _, err := NewConfigManager(m.path, loaded, m.engine, m.store, m.monitor, m.events, testLogger()); err == nil {
		t.Fatal("startup silently accepted different file bytes than it loaded")
	}
}

func TestConfigRevisionPreviewAndConfirmation(t *testing.T) {
	m, a, cfg := managerFixture(t)
	lines := revisionAPI + "/groups/test/upstreams"
	expectCode(t, adminRequest(a, "PUT", lines, `{"name":"primary","url":"https://first.invalid","tls_insecure_skip_verify":true}`), 200)
	expectCode(t, adminRequest(a, "POST", lines, `{"name":"second","url":"https://second.invalid"}`), 201)
	expectCode(t, adminRequest(a, "POST", lines, `{"name":"same","url":"https://same.invalid","tls_insecure_skip_verify":true}`), 201)
	base := getRevisionSnapshot(t, a)
	candidate, err := Parse([]byte(base.YAML))
	if err != nil {
		t.Fatal(err)
	}
	g := candidate.Group("test")
	g.Upstreams[0].TLSInsecureSkipVerify = false
	g.Upstreams[1].TLSInsecureSkipVerify = true // replaces the first insecure line at equal count
	g.Upstreams[2].Comment = "metadata only"
	g.Upstreams = append(g.Upstreams, UpstreamConfig{Name: "plain-http", URL: "http://plain.invalid", TLSInsecureSkipVerify: true})
	missingCA := filepath.Join(cfg.DataDir, "no-local-ca.pem")
	g.Upstreams[1].TLSCAFile = missingCA
	newAddr := freeAddress(t)
	candidate.Groups = append(candidate.Groups, GroupConfig{Name: "added", Listen: newAddr})
	raw, err := candidate.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]string{"yaml": string(raw)})
	if err != nil {
		t.Fatal(err)
	}
	backup := readRevisionFile(t, m.path+".bak")
	// The config is deliberately absent; preview may read neither it nor the missing CA.
	if err := os.Rename(m.path, m.path+".external"); err != nil {
		t.Fatal(err)
	}
	preview := configAPIRequest(a, "POST", revisionAPI+"/config/preview", string(encoded), "application/json; charset=utf-8", base.Revision)
	expectCode(t, preview, 200)
	var out configPreview
	if err := json.Unmarshal(preview.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Revision != base.Revision || !reflect.DeepEqual(out.NewTLSSkipVerify, []previewRouteRef{{"test", "second"}}) || !reflect.DeepEqual(out.AffectedServices, []serviceImpact{{"test", "changed"}, {"added", "added"}}) || strings.Contains(preview.Body.String(), missingCA) {
		t.Fatalf("unexpected preview: %s", preview.Body.String())
	}
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Fatalf("preview changed the absent config: %v", err)
	}
	assertPort(t, newAddr, false)
	if err := os.Rename(m.path+".external", m.path); err != nil {
		t.Fatal(err)
	}
	// Actual commit must verify the local CA despite successful preview.
	expectCode(t, configAPIRequest(a, "POST", revisionAPI+"/config", string(encoded), "application/json", base.Revision), 400)
	if getRevisionSnapshot(t, a).Revision != base.Revision || readRevisionFile(t, m.path) != base.YAML || readRevisionFile(t, m.path+".bak") != backup || m.cfg.Group("added") != nil {
		t.Fatal("failed CA validation changed configuration")
	}
	assertPort(t, newAddr, false)
	expectCode(t, adminRequest(a, "PUT", revisionAPI+"/settings", `{"log":{"level":"warn"}}`), 200)
	expectCode(t, configAPIRequest(a, "PUT", revisionAPI+"/config", string(raw), "application/yaml", base.Revision), 412)
	expectCode(t, configAPIRequest(a, "POST", revisionAPI+"/config/preview", string(raw), "application/yaml", base.Revision), 412)
	fresh := getRevisionSnapshot(t, a)
	expectCode(t, configAPIRequest(a, "POST", revisionAPI+"/config", `{"yaml":`+fmt.Sprintf("%q", fresh.YAML)+`}`, "application/json", fresh.Revision), 200)
}

func TestConfigPreviewDetectsSameNameWithNewTarget(t *testing.T) {
	old := testConfig(UpstreamConfig{Name: "line", URL: "https://old.invalid", TLSInsecureSkipVerify: true})
	next := testConfig(UpstreamConfig{Name: "line", URL: "https://new.invalid", TLSInsecureSkipVerify: true})
	if got := previewDiff(old, next, `"tag"`, nil).NewTLSSkipVerify; !reflect.DeepEqual(got, []previewRouteRef{{"test", "line"}}) {
		t.Fatalf("target replacement did not warn: %v", got)
	}
}

func TestConfigRevisionOptionalIncrementalCompatibility(t *testing.T) {
	_, a, _ := managerFixture(t)
	first := getRevisionSnapshot(t, a)
	for _, tc := range []struct{ path, body string }{
		{"/settings", `{"log":{"level":"warn"}}`}, {"/groups", `{"name":"test","comment":"change"}`},
		{"/groups/test/upstreams", `{"name":"primary","comment":"change"}`}, {"/groups/test/upstreams/order", `{"order":["primary"]}`},
	} {
		current := getRevisionSnapshot(t, a)
		expectCode(t, configAPIRequest(a, "PUT", revisionAPI+tc.path, tc.body, "application/json", current.Revision), 200)
		expectCode(t, configAPIRequest(a, "PUT", revisionAPI+tc.path, tc.body, "application/json", first.Revision), 412)
		expectCode(t, adminRequest(a, "PUT", revisionAPI+tc.path, tc.body), 200)
	}
}
