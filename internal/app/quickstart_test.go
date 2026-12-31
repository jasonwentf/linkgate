package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const quickstartGroups = "/__linkgate/v1/groups"

func quickstartStatus(t *testing.T, a *AdminServer) (string, []GroupState) {
	t.Helper()
	w := adminRequest(a, http.MethodGet, "/__linkgate/v1/status", "")
	expectCode(t, w, http.StatusOK)
	var body struct {
		Revision string       `json:"revision"`
		Groups   []GroupState `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Revision, body.Groups
}

func quickstartGroup(t *testing.T, groups []GroupState, name string) GroupState {
	t.Helper()
	for _, g := range groups {
		if g.Name == name {
			return g
		}
	}
	t.Fatalf("missing service %q in status", name)
	return GroupState{}
}

func quickstartUpstream(t *testing.T, g GroupState, name string) UpstreamState {
	t.Helper()
	for _, u := range g.Upstreams {
		if u.Name == name {
			return u
		}
	}
	t.Fatalf("missing line %q in service %q", name, g.Name)
	return UpstreamState{}
}

func quickstartGroupBody(name, listen, primaryURL, backupURL string) string {
	return fmt.Sprintf(`{"name":%q,"listen":%q,"protocol":"http","path_mode":"segments","strip_prefix":"/v1",`+
		`"timeout_overrides":{"reconnect_after_idle":"1ms"},`+
		`"upstreams":[{"name":"primary","url":%q,"priority":10},{"name":"backup","url":%q,"priority":20}]}`,
		name, listen, primaryURL, backupURL)
}

func quickstartPath(t *testing.T, hits <-chan string, want string) {
	t.Helper()
	select {
	case got := <-hits:
		if got != want {
			t.Fatalf("upstream request URI = %q, want %q", got, want)
		}
	default:
		t.Fatalf("upstream did not receive %q", want)
	}
	if len(hits) != 0 {
		t.Fatal("upstream received an unexpected extra request")
	}
}

func quickstartConfigGroup(groups []GroupConfig, name string) *GroupConfig {
	for i := range groups {
		if groups[i].Name == name {
			return &groups[i]
		}
	}
	return nil
}

func TestQuickstartReadyServiceProbeTrafficFailoverAndRejection(t *testing.T) {
	m, a, cfg := managerFixture(t)
	initial := getRevisionSnapshot(t, a)

	primaryPaths := make(chan string, 8)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryPaths <- r.RequestURI
		_, _ = io.WriteString(w, "tool-ok")
	}))
	t.Cleanup(primary.Close)

	var backupGood atomic.Bool
	var backupHits atomic.Int32
	backupPaths := make(chan string, 8)
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		if !backupGood.Load() {
			http.Error(w, "backup unhealthy", http.StatusBadGateway)
			return
		}
		backupPaths <- r.RequestURI
		_, _ = io.WriteString(w, "backup-ok")
	}))
	t.Cleanup(backup.Close)

	primaryBase := primary.URL + "/base/a%2Fb"
	backupBase := backup.URL + "/base/a%2Fb"
	quickAddr := freeAddress(t)

	// One ready-to-use POST creates the service, both lines, segments mode and
	// the edit-baseline check together.
	expectCode(t, configAPIRequest(a, http.MethodPost, quickstartGroups,
		quickstartGroupBody("quick", quickAddr, primaryBase, backupBase), "", initial.Revision), http.StatusCreated)

	created := getRevisionSnapshot(t, a)
	if created.Revision == initial.Revision || created.YAML == initial.YAML {
		t.Fatal("POST /groups did not publish a new revision and YAML")
	}
	if got := readRevisionFile(t, m.path); got != created.YAML {
		t.Fatal("accepted snapshot and disk config diverged")
	}
	if got := readRevisionFile(t, m.path+".bak"); got != initial.YAML {
		t.Fatal("backup does not hold the previous generation")
	}
	if !strings.Contains(created.YAML, "path_mode: segments") || !strings.Contains(created.YAML, "strip_prefix: /v1") {
		t.Fatalf("accepted YAML lacks segments settings: %s", created.YAML)
	}
	gcfg := quickstartConfigGroup(created.Groups, "quick")
	if gcfg == nil || gcfg.PathMode != pathModeSegments || gcfg.StripPrefix != "/v1" || len(gcfg.Upstreams) != 2 {
		t.Fatalf("accepted service = %+v, want segments mode with two lines", gcfg)
	}
	rev, groups := quickstartStatus(t, a)
	if rev != created.Revision {
		t.Fatalf("status revision = %q, want fresh config revision %q", rev, created.Revision)
	}
	if len(groups) != 2 {
		t.Fatalf("status has %d services after POST, want 2", len(groups))
	}
	qg := quickstartGroup(t, groups, "quick")
	if qg.Listen != quickAddr || len(qg.Upstreams) != 2 {
		t.Fatalf("status service = %+v", qg)
	}

	// A manual probe may update probe counters, but it is not inbound request data.
	probe := adminRequest(a, http.MethodPost, "/__linkgate/v1/probe?group=quick&upstream=primary", "")
	expectCode(t, probe, http.StatusOK)
	var result ProbeResult
	if err := json.Unmarshal(probe.Body.Bytes(), &result); err != nil || !result.OK || result.HTTPStatus != http.StatusOK {
		t.Fatalf("manual probe = %+v (%v)", result, err)
	}
	quickstartPath(t, primaryPaths, "/base/a%2Fb/health")
	rev, groups = quickstartStatus(t, a)
	if rev != created.Revision {
		t.Fatal("probe changed the accepted revision")
	}
	qg = quickstartGroup(t, groups, "quick")
	if !qg.LastRequestAt.IsZero() {
		t.Fatalf("probe faked service last_request_at: %v", qg.LastRequestAt)
	}
	primaryState := quickstartUpstream(t, qg, "primary")
	backupState := quickstartUpstream(t, qg, "backup")
	if primaryState.RequestsOK != 0 || primaryState.RequestsFailed != 0 || primaryState.SelectedTotal != 0 ||
		!primaryState.LastRequestAt.IsZero() || !primaryState.LastQualifiedSuccessAt.IsZero() {
		t.Fatalf("probe populated inbound request fields: %+v", primaryState)
	}
	if primaryState.ProbeSuccesses != 1 || !primaryState.LastProbeOK || primaryState.LastProbeAt.IsZero() {
		t.Fatalf("probe evidence not recorded separately: %+v", primaryState)
	}
	if backupState.RequestsOK != 0 || backupState.ProbeSuccesses != 0 || !backupState.LastProbeAt.IsZero() || backupHits.Load() != 0 {
		t.Fatalf("probe touched the backup line: %+v hits=%d", backupState, backupHits.Load())
	}

	client := &http.Client{Timeout: 3 * time.Second}
	sendTool := func() (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, "http://"+quickAddr+"/v1/chat/completions?x=a%2Fb",
			strings.NewReader(`{"model":"synthetic"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "synthetic-tool/1.0")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, string(body)
	}

	status, body := sendTool()
	if status != http.StatusOK || body != "tool-ok" {
		t.Fatalf("first tool request = %d %q, want primary response", status, body)
	}
	quickstartPath(t, primaryPaths, "/base/a%2Fb/chat/completions?x=a%2Fb")
	if backupHits.Load() != 0 {
		t.Fatalf("healthy primary sent traffic to backup: %d hits", backupHits.Load())
	}
	rev, groups = quickstartStatus(t, a)
	if rev != created.Revision {
		t.Fatal("request changed the accepted revision")
	}
	qg = quickstartGroup(t, groups, "quick")
	if qg.LastRequestAt.IsZero() {
		t.Fatal("real inbound request did not populate service last_request_at")
	}
	primaryState = quickstartUpstream(t, qg, "primary")
	backupState = quickstartUpstream(t, qg, "backup")
	if primaryState.RequestsOK != 1 || primaryState.RequestsFailed != 0 || primaryState.SelectedTotal != 1 ||
		primaryState.FailoversOut != 0 || primaryState.LastRequestAt.IsZero() || primaryState.LastQualifiedSuccessAt.IsZero() {
		t.Fatalf("first inbound request counters = %+v", primaryState)
	}
	if backupState.RequestsOK != 0 || backupState.RequestsFailed != 0 || backupState.SelectedTotal != 0 {
		t.Fatalf("backup unexpectedly recorded inbound traffic: %+v", backupState)
	}

	// Close only the primary; after the idle reconnect guard the next attempt
	// fails dialing before GotConn, so it must switch to the now-good backup.
	primary.Close()
	backupGood.Store(true)
	time.Sleep(20 * time.Millisecond)
	status, body = sendTool()
	if status != http.StatusOK || body != "backup-ok" {
		t.Fatalf("failover request = %d %q, want backup response", status, body)
	}
	quickstartPath(t, backupPaths, "/base/a%2Fb/chat/completions?x=a%2Fb")
	select {
	case got := <-primaryPaths:
		t.Fatalf("closed primary unexpectedly received %q", got)
	default:
	}
	rev, groups = quickstartStatus(t, a)
	if rev != created.Revision {
		t.Fatal("failover changed the accepted revision")
	}
	qg = quickstartGroup(t, groups, "quick")
	primaryState = quickstartUpstream(t, qg, "primary")
	backupState = quickstartUpstream(t, qg, "backup")
	if primaryState.RequestsOK != 1 || primaryState.RequestsFailed != 1 || primaryState.FailoversOut != 1 || primaryState.SelectedTotal != 1 {
		t.Fatalf("primary after failover = %+v", primaryState)
	}
	if backupState.RequestsOK != 1 || backupState.RequestsFailed != 0 || backupState.SelectedTotal != 1 || backupState.SelectedAsBackup != 1 {
		t.Fatalf("backup after failover = %+v", backupState)
	}
	eventsResp := adminRequest(a, http.MethodGet, "/__linkgate/v1/events?group=quick&kind=failover", "")
	expectCode(t, eventsResp, http.StatusOK)
	var events struct {
		Events []Event `json:"events"`
	}
	if err := json.Unmarshal(eventsResp.Body.Bytes(), &events); err != nil {
		t.Fatal(err)
	}
	if len(events.Events) != 1 || events.Events[0].From != "primary" || events.Events[0].To != "backup" {
		t.Fatalf("failover events = %+v, want one primary->backup", events.Events)
	}

	// Rejected writes must not disturb listeners, accepted YAML, backup or revision.
	beforeSnap := getRevisionSnapshot(t, a)
	beforeYAML := readRevisionFile(t, m.path)
	beforeBackup := readRevisionFile(t, m.path+".bak")

	assertRejected := func(label, body, revision string, wantCode int, attempted string) {
		t.Helper()
		w := configAPIRequest(a, http.MethodPost, quickstartGroups, body, "", revision)
		expectCode(t, w, wantCode)
		if after := getRevisionSnapshot(t, a); !reflect.DeepEqual(after, beforeSnap) {
			t.Fatalf("%s: accepted snapshot changed, got %+v want %+v", label, after, beforeSnap)
		}
		if got := readRevisionFile(t, m.path); got != beforeYAML {
			t.Fatalf("%s: disk config changed", label)
		}
		if got := readRevisionFile(t, m.path+".bak"); got != beforeBackup {
			t.Fatalf("%s: backup changed", label)
		}
		rev, groups := quickstartStatus(t, a)
		if rev != beforeSnap.Revision {
			t.Fatalf("%s: status revision = %q, want %q", label, rev, beforeSnap.Revision)
		}
		if len(groups) != 2 {
			t.Fatalf("%s: status has %d services, want 2", label, len(groups))
		}
		for _, g := range groups {
			if g.Name != "test" && g.Name != "quick" {
				t.Fatalf("%s: unexpected service %q", label, g.Name)
			}
			if len(g.Upstreams) == 0 {
				t.Fatalf("%s: empty service %q", label, g.Name)
			}
		}
		if m.cfg.Group("quick") == nil || len(m.cfg.Groups) != 2 {
			t.Fatalf("%s: runtime config changed", label)
		}
		assertPort(t, attempted, false)
		assertPort(t, quickAddr, true)
		assertPort(t, cfg.Groups[0].Listen, true)
		assertPort(t, cfg.Admin.Listen, true)
		entries, err := os.ReadDir(cfg.DataDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".linkgate-config-") {
				t.Fatalf("%s: staged config file leaked: %s", label, entry.Name())
			}
		}
	}

	// Duplicate service name, valid edit baseline.
	dupAddr := freeAddress(t)
	assertRejected("duplicate name", quickstartGroupBody("quick", dupAddr, primaryBase, backupBase), beforeSnap.Revision, http.StatusConflict, dupAddr)

	// Port already held by another listener.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { occupied.Close() })
	occupiedAddr := occupied.Addr().String()
	expectCode(t, configAPIRequest(a, http.MethodPost, quickstartGroups,
		quickstartGroupBody("blocked", occupiedAddr, primaryBase, backupBase), "", beforeSnap.Revision), http.StatusConflict)
	if after := getRevisionSnapshot(t, a); !reflect.DeepEqual(after, beforeSnap) {
		t.Fatal("occupied port changed the accepted snapshot")
	}
	if got := readRevisionFile(t, m.path); got != beforeYAML || readRevisionFile(t, m.path+".bak") != beforeBackup {
		t.Fatal("occupied port changed config or backup")
	}
	rev, groups = quickstartStatus(t, a)
	if rev != beforeSnap.Revision || len(groups) != 2 || quickstartConfigGroup(m.cfg.Groups, "blocked") != nil {
		t.Fatalf("occupied port left status revision=%q services=%d", rev, len(groups))
	}
	assertPort(t, occupiedAddr, true)
	assertPort(t, quickAddr, true)
	assertPort(t, cfg.Groups[0].Listen, true)
	assertPort(t, cfg.Admin.Listen, true)

	// Stale edit baseline: a fresh-looking body must be rejected at the boundary.
	staleAddr := freeAddress(t)
	assertRejected("stale baseline", quickstartGroupBody("late", staleAddr, primaryBase, backupBase), initial.Revision, http.StatusPreconditionFailed, staleAddr)

	// The original service still forwards through the same listener after all rejects.
	status, body = sendTool()
	if status != http.StatusOK || body != "backup-ok" {
		t.Fatalf("old listener after rejects = %d %q", status, body)
	}
	quickstartPath(t, backupPaths, "/base/a%2Fb/chat/completions?x=a%2Fb")
}
