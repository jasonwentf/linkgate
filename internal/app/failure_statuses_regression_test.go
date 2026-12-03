package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestFailureStatusesRejectNullElementsInYAMLAndJSON(t *testing.T) {
	const yamlPrefix = `groups:
- name: test
  upstreams:
  - name: primary
    kind: cf
    url: http://upstream.invalid
    failure_statuses: `
	for _, tc := range []struct{ value, want string }{
		{"[null]", "failure_statuses[0]"},
		{"[503, null]", "failure_statuses[1]"},
		{"[503, Null]", "failure_statuses[1]"},
		{"[]\n    typoo: true", "typoo"},
		{"[]\n    probe:\n      typoo: http", "typoo"},
	} {
		if _, err := Parse([]byte(yamlPrefix + tc.value)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("YAML %q = %v, want error containing %q", tc.value, err, tc.want)
		}
	}
	aliasNull := strings.Replace(yamlPrefix, "    failure_statuses: ", "    comment: &unset ~\n    failure_statuses: ", 1) + "[503, *unset]"
	if _, err := Parse([]byte(aliasNull)); err == nil || !strings.Contains(err.Error(), "failure_statuses[1]") {
		t.Errorf("YAML alias to null was not rejected: %v", err)
	}
	for _, tc := range []struct {
		value string
		want  []int
	}{{"null", nil}, {"~", nil}, {"[]", []int{}}, {"[503]", []int{503}}} {
		cfg, err := Parse([]byte(yamlPrefix + tc.value))
		if err != nil {
			t.Fatal(err)
		}
		assertStatuses(t, cfg.Groups[0].Upstreams[0].FailureStatuses, tc.want)
	}

	m, a, old := managerFixture(t)
	const path = "/__linkgate/v1/groups/test/upstreams"
	for _, tc := range []struct{ value, want string }{
		{"[null]", "failure_statuses[0]"},
		{"[503, null]", "failure_statuses[1]"},
	} {
		body := `{"name":"primary","failure_statuses":` + tc.value + `}`
		var route UpstreamConfig
		if err := json.Unmarshal([]byte(body), &route); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("JSON %q = %v, want error containing %q", tc.value, err, tc.want)
		}
		response := adminRequest(a, http.MethodPut, path, body)
		expectCode(t, response, http.StatusBadRequest)
		if !strings.Contains(response.Body.String(), tc.want) || m.cfg != old {
			t.Fatalf("invalid JSON updated cfg or did not identify invalid element: %s", response.Body.String())
		}
	}
}

func TestFailureStatusesPreserveFourPoliciesAcrossCRUDReloadAndLoad(t *testing.T) {
	m, a, _ := managerFixture(t)
	const path = "/__linkgate/v1/groups/test/upstreams"
	cases := []struct {
		name, patch, source string
		configured, codes   []int
	}{
		{"inherit", "", "channel_default", nil, []int{524}},
		{"disabled", `,"failure_statuses":[]`, "line_explicit", []int{}, []int{}},
		{"replace", `,"failure_statuses":[503]`, "line_explicit", []int{503}, []int{503}},
		{"both", `,"failure_statuses":[503,524]`, "line_explicit", []int{503, 524}, []int{503, 524}},
	}
	for _, tc := range cases {
		body := fmt.Sprintf(`{"name":%q,"kind":"cf","url":"http://upstream.invalid"%s}`, tc.name, tc.patch)
		expectCode(t, adminRequest(a, http.MethodPost, path, body), http.StatusCreated)
	}
	check := func(stage string, cfg *Config) {
		t.Helper()
		for _, tc := range cases {
			u := findUpstream(cfg.Group("test"), tc.name)
			if u == nil {
				t.Fatalf("%s: route %q missing", stage, tc.name)
			}
			if (u.FailureStatuses == nil) != (tc.configured == nil) || !equalInts(u.FailureStatuses, tc.configured) {
				t.Fatalf("%s: route %q configured codes = %#v, want %#v", stage, tc.name, u.FailureStatuses, tc.configured)
			}
			p := resolveLinePolicy(cfg, *u)
			if p.FailureStatusesSource != tc.source || !equalInts(p.FailureStatuses, tc.codes) {
				t.Fatalf("%s: route %q policy = %s %v, want %s %v", stage, tc.name, p.FailureStatusesSource, p.FailureStatuses, tc.source, tc.codes)
			}
		}
	}
	check("create", m.cfg)
	for _, tc := range cases {
		expectCode(t, adminRequest(a, http.MethodPut, path, fmt.Sprintf(`{"name":%q,"comment":"unrelated edit"}`, tc.name)), http.StatusOK)
	}
	expectCode(t, adminRequest(a, http.MethodPut, "/__linkgate/v1/groups", `{"name":"test","comment":"group edit"}`), http.StatusOK)
	check("unrelated CRUD", m.cfg)

	raw, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.path, append(raw, []byte("\n# external edit\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	old := m.cfg
	if err := m.Reload(); err != nil || m.cfg == old {
		t.Fatalf("hot reload did not publish a new generation: %v", err)
	}
	check("hot reload", m.cfg)
	loaded, err := Load(m.path)
	if err != nil {
		t.Fatal(err)
	}
	check("fresh Load", loaded)
}

func TestInFlightRequestUsesPreviousFailureStatuses(t *testing.T) {
	m, a, _ := managerFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/in-flight" {
			close(entered)
			<-release
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()

	const path = "/__linkgate/v1/groups/test/upstreams"
	expectCode(t, adminRequest(a, http.MethodPut, path, fmt.Sprintf(`{"name":"primary","url":%q,"failure_statuses":[503]}`, upstream.URL)), http.StatusOK)
	oldHandler := m.engine.Handler("test")
	oldResponse := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		oldHandler.ServeHTTP(oldResponse, httptest.NewRequest(http.MethodGet, "/in-flight", nil))
	}()
	waitSignal(t, entered)
	expectCode(t, adminRequest(a, http.MethodPut, path, `{"name":"primary","failure_statuses":[]}`), http.StatusOK)
	seq := m.events.LastSeq()
	unblock()
	waitSignal(t, done)
	expectCode(t, oldResponse, http.StatusServiceUnavailable)

	// The old stream must take the line-failure branch without writing into the
	// new generation's state table. The accounting event distinguishes the two.
	events := m.events.Since(seq, 20)
	if len(events) != 1 || events[0].Kind != "health" || events[0].Status != http.StatusServiceUnavailable || events[0].Upstream != "primary" {
		t.Fatalf("old policy did not classify the in-flight response as a route fault: %+v", events)
	}
	if state := testState(t, m.store, m.cfg, "primary"); state.RequestsFailed != 0 || state.ConsecutiveFailures != 0 {
		t.Fatalf("in-flight request wrote to the new generation: %+v", state)
	}

	seq = m.events.LastSeq()
	newResponse := httptest.NewRecorder()
	m.engine.Handler("test").ServeHTTP(newResponse, httptest.NewRequest(http.MethodGet, "/after-reload", nil))
	expectCode(t, newResponse, http.StatusServiceUnavailable)
	events = m.events.Since(seq, 20)
	if len(events) != 1 || events[0].Kind != "request" || events[0].Status != http.StatusServiceUnavailable {
		t.Fatalf("new policy did not classify its own response as an upstream HTTP error: %+v", events)
	}
	if state := testState(t, m.store, m.cfg, "primary"); state.RequestsFailed != 1 || state.ConsecutiveFailures != 0 {
		t.Fatalf("new generation counted 503 as a route fault: %+v", state)
	}
}
