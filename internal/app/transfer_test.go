package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const transferAPI = "/__linkgate/v1/transfer/"

func transferJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func transferRequest(t *testing.T, a *AdminServer, action string, body any, revision string, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := configAPIRequest(a, "POST", transferAPI+action, transferJSON(t, body), "application/json", revision)
	expectCode(t, w, status)
	return w
}

func transferPreviewRequest(t *testing.T, a *AdminServer, draft transferDraft, rev string) transferPreview {
	t.Helper()
	w := transferRequest(t, a, "preview", draft, rev, 200)
	if w.Header().Get("ETag") != rev || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("wrong preview headers: %v", w.Header())
	}
	var p transferPreview
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || p.Revision != rev {
		t.Fatalf("invalid preview: %v %s", err, w.Body.String())
	}
	return p
}

func transferPtr[T any](v T) *T { return &v }

func transferPort(t *testing.T, a string) int {
	t.Helper()
	p, err := net.ResolveTCPAddr("tcp", a) // callers use numeric loopback only
	if err != nil {
		t.Fatal(err)
	}
	return p.Port
}

func transferPortAddress(p int) string { return fmt.Sprintf("127.0.0.1:%d", p) }

func transferExample(services int) transferFile {
	f := transferFile{transferFormat, transferVersion, "personal", []transferService{}}
	for i := 1; i <= services; i++ {
		f.Services = append(f.Services, transferService{ID: fmt.Sprintf("service-%d", i), Routes: []transferRoute{{
			ID: "line-1", Origin: "http://127.0.0.1:1", Kind: "direct", Priority: transferPtr(10), Enabled: boolPtr(true),
			Probe: transferProbe{Type: "http", Method: "GET", Timeout: Duration{3 * time.Second}, TimeoutSource: "channel_default"},
		}}, Requirements: []transferRequirement{}})
	}
	return f
}

func transferHasIssue(p transferServicePreview, code string) bool {
	for _, x := range p.Issues {
		if x.Code == code {
			return true
		}
	}
	return false
}

func TestTransferExportPrivacyAndPortablePolicies(t *testing.T) {
	m, a, _ := managerFixture(t)
	type envelope struct{ File transferFile }
	const visibleOrigin = "https://HOST_marker.invalid:9443"
	const filename = "/private/PATH_marker.pem"
	if err := m.Mutate(func(c *Config) error {
		g := &c.Groups[0]
		g.Name, g.Comment, g.PathMode, g.StripPrefix = "GROUP_marker", "NOTE_marker", "legacy", "/STRIP_marker"
		g.TimeoutOverrides.DisableCompression = boolPtr(false)
		g.AddHeaders = map[string]string{"X-GROUP-KEY_marker": "GROUP-VALUE_marker"}
		g.UARules = []UARuleConfig{{Match: "contains:UA_marker", Line: "ROUTE_marker"}}
		g.Upstreams = []UpstreamConfig{
			{Name: "ROUTE_marker", URL: visibleOrigin + "/URLPATH_marker", Comment: "ROUTE-NOTE_marker", Kind: "cf", Priority: transferPtr(0), Enabled: boolPtr(false),
				Probe: ProbeConfig{Path: "/PROBE_marker", SuppressOnRecentSuccess: boolPtr(false)}, KeepClientHost: true, MaxBodyBytes: 123,
				Headers: map[string]string{"X-LINE-KEY_marker": "LINE-VALUE_marker"}, FailureStatuses: failureStatuses{}, TLSServerName: "SNI_marker", Host: "HOST-OVERRIDE_marker", TLSInsecureSkipVerify: true},
			{Name: "SECOND_marker", URL: "https://USER_marker:PASS_marker@URLAUTH_marker.invalid/BASE_marker?QUERY_marker#FRAG_marker", Kind: "CUSTOM-KIND_marker"},
			{Name: "THIRD_marker", URL: "https://THIRD-HOST_marker.invalid", Kind: "cf"},
		}
		c.Groups = append(c.Groups, GroupConfig{Name: "EMPTY_marker", Listen: freeAddress(t)})
		c.UI.SortMode, c.UI.ServiceOrder = "manual", []string{"EMPTY_marker", "GROUP_marker"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Put a path in the accepted in-memory fixture without ever touching it;
	// the export and pure preview must not load it.
	m.mu.Lock()
	g := *m.saved
	g.Groups = append([]GroupConfig{}, g.Groups...)
	g.Groups[0].Upstreams = append([]UpstreamConfig{}, g.Groups[0].Upstreams...)
	g.Groups[0].Upstreams[0].TLSCAFile, g.Groups[0].Upstreams[0].TLSInsecureSkipVerify = filename, false
	m.saved = &g
	m.mu.Unlock()

	w := transferRequest(t, a, "export", map[string]any{"all": true}, m.revision(), 200)
	if strings.Contains(w.Body.String(), "_marker") || strings.Contains(w.Body.String(), filename) {
		t.Fatalf("anonymous response leaked: %s", w.Body.String())
	}
	var template envelope
	if err := json.Unmarshal(w.Body.Bytes(), &template); err != nil || validateTransferFile(template.File) != nil {
		t.Fatalf("invalid anonymous file: %v %s", err, w.Body.String())
	}
	file := template.File
	if len(file.Services) != 2 || len(file.Services[0].Routes) != 0 || len(file.Services[1].Routes) != 3 {
		t.Fatalf("wrong relative order: %s", w.Body.String())
	}
	s := file.Services[1]
	r := s.Routes[0]
	if r.Kind != "cf" || r.Priority != nil || r.Enabled == nil || *r.Enabled || !r.KeepClientHost || r.MaxBodyBytes != 0 ||
		r.FailureStatuses != nil || r.Probe.Timeout.Duration != 0 || r.Probe.TimeoutPolicy != "channel_default" || r.Probe.SuppressOnRecentSuccess == nil || *r.Probe.SuppressOnRecentSuccess ||
		s.HTTP != nil || s.Policy == nil || s.Policy.Compression != "automatic" || s.Routes[2].Policy.Failure != "channel_default" {
		t.Fatalf("portable policy was lost: %s", w.Body.String())
	}
	private := transferExportRequest{Mode: "personal", Services: []string{"GROUP_marker"}, Keep: transferKeep{true, true, true}}
	w = transferRequest(t, a, "export", private, m.revision(), 200)
	var personal envelope
	if err := json.Unmarshal(w.Body.Bytes(), &personal); err != nil || validateTransferFile(personal.File) != nil {
		t.Fatalf("invalid personal file: %v %s", err, w.Body.String())
	}
	for _, secret := range []string{"NOTE_marker", "STRIP_marker", "URLPATH_marker", "PROBE_marker", "KEY_marker", "VALUE_marker", "SNI_marker", "HOST-OVERRIDE_marker", "USER_marker", "PASS_marker", "URLAUTH_marker", "BASE_marker", "QUERY_marker", "FRAG_marker", "CUSTOM-KIND_marker", filename, "UA_marker"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Fatalf("personal response leaked %q", secret)
		}
	}
	if p := personal.File.Services[0]; p.Name != "GROUP_marker" || p.Port == 0 || p.Routes[0].Origin != visibleOrigin || p.Routes[0].Name != "ROUTE_marker" || *p.Routes[0].Priority != 0 || p.Routes[0].MaxBodyBytes != 123 || p.Routes[0].FailureStatuses == nil || len(*p.Routes[0].FailureStatuses) != 0 {
		t.Fatalf("personal opt-ins lost: %+v", p)
	}
	private.Keep = transferKeep{}
	w = transferRequest(t, a, "export", private, m.revision(), 200)
	if strings.Contains(w.Body.String(), "_marker") {
		t.Fatal("personal without opts disclosed identities")
	}
	w = transferRequest(t, a, "export", map[string]any{"services": []string{"GROUP_marker", "EMPTY_marker"}}, m.revision(), 200)
	if !strings.Contains(w.Body.String(), `"id":"service-2"`) {
		t.Fatal("multi-selection omitted a service")
	}
	p := transferPreviewRequest(t, a, transferDraft{File: file, Choices: []transferChoice{{ServiceID: "service-2", Action: "add", Port: transferPtr(15001)}}, AllowOrigins: true}, m.revision())
	if p.Ready || p.PreviewToken != "" {
		t.Fatal("complex dependencies must block")
	}
	for _, code := range []string{"rules_unsupported", "headers_unsupported", "route_headers_unsupported", "trust_unsupported", "host_override_unsupported", "custom_kind_unsupported", "url_parts_unsupported", "custom_route_policy_unsupported", "probe_path_required", "strip_prefix_required"} {
		if !transferHasIssue(p.Services[1], code) {
			t.Fatalf("missing %s: %+v", code, p)
		}
	}
}

func TestTransferRoutesAreProtectedAndStrict(t *testing.T) {
	m, a, _ := managerFixture(t)
	for _, endpoint := range []string{"export", "preview", "apply"} {
		r := httptest.NewRequest("POST", transferAPI+endpoint, strings.NewReader("{}"))
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		expectCode(t, w, 401)
		r = httptest.NewRequest("POST", transferAPI+endpoint, strings.NewReader("{}"))
		r.Header.Set("X-Linkgate-Token", a.Token())
		r.Header.Set("Origin", "https://foreign.invalid")
		w = httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		expectCode(t, w, 403)
		expectCode(t, adminRequest(a, "GET", transferAPI+endpoint, ""), 405)
	}
	const empty = `{"format":"linkgate-transfer","version":2,"mode":"template","services":[]}`
	const dependency = `{"format":"linkgate-transfer","version":2,"mode":"template","services":[{"id":"service-1","routes":[],"requirements":[],"tls_ca_file":"/PATH_marker"}]}`
	for _, tc := range []struct{ body, code string }{
		{`{"file":` + empty + `,"File":` + empty + `}`, "invalid_transfer_json_or_fields"},
		{`{"file":` + empty + `,"file":` + empty + `}`, "invalid_transfer_json_or_fields"},
		{`{"file":` + dependency + `}`, "invalid_transfer_json_or_fields"},
		{`{"file":` + empty + `} {}`, "invalid_transfer_json_or_fields"},
		{`{"file":` + strings.Replace(empty, `[]`, `null`, 1) + `}`, "invalid_transfer_json_or_fields"},
		{`{"file":` + strings.Replace(empty, `"version":2`, `"version":12`, 1) + `}`, "unsupported_transfer_version"},
		{`{"file":` + strings.Replace(empty, `linkgate-transfer`, `full-backup`, 1) + `}`, "invalid_transfer_format"},
		{`{"file":` + strings.Replace(empty, `[]`, `[{"id":"service-1","name":"IDENTITY_marker","routes":[],"requirements":[]}]`, 1) + `}`, "invalid_transfer_file"},
		{`{"file":` + strings.Replace(empty, `[]`, `[{"id":"service-1","id":"service-1","routes":[],"requirements":[]}]`, 1) + `}`, "invalid_transfer_json_or_fields"},
	} {
		w := configAPIRequest(a, "POST", transferAPI+"preview", tc.body, "application/json", m.revision())
		expectCode(t, w, 400)
		if strings.TrimSpace(w.Body.String()) != `{"error":"`+tc.code+`"}` {
			t.Fatalf("unsanitized or wrong error: %s", w.Body.String())
		}
	}
	w := configAPIRequest(a, "POST", transferAPI+"preview", strings.Repeat("[", transferMaxBytes+1), "application/json", m.revision())
	expectCode(t, w, 413)
	w = configAPIRequest(a, "POST", transferAPI+"preview", `{"file":`+empty+`}`, "application/json", "")
	expectCode(t, w, 428)
	w = configAPIRequest(a, "POST", transferAPI+"preview", `{"file":`+empty+`}`, "application/json", "*")
	expectCode(t, w, 412)
	// The independent file is not accepted by the whole-config endpoint.
	w = configAPIRequest(a, "PUT", "/__linkgate/v1/config", empty, "application/yaml", m.revision())
	expectCode(t, w, 400)
}

func TestTransferPureThenApplyPreservesPausedAndPending(t *testing.T) {
	primaryURL, primary := pauseUpstream(t, "primary")
	backupURL, _ := pauseUpstream(t, "backup")
	newURL, incoming := pauseUpstream(t, "imported")
	m, a := pauseFixture(t, primaryURL, backupURL, true)
	nextAdmin := freeAddress(t)
	if err := m.mutateSettings(m.revision(), func(cfg *Config) error {
		cfg.Admin.Listen = nextAdmin
		cfg.Log.File = filepath.Join(t.TempDir(), "unused.log")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	client, dataURL := pauseClient(t, m)
	rev := m.revision()
	oldDisk, oldBak := pauseRead(t, m.path), pauseRead(t, m.path+".bak")
	f := transferExample(1)
	f.Services[0].PathMode = pathModeSegments
	f.Services[0].Routes = []transferRoute{
		{ID: "line-1", Kind: "cf", Enabled: boolPtr(false), Priority: transferPtr(0), MaxBodyBytes: 99, FailureStatuses: transferPtr(failureStatuses{}),
			Probe: transferProbe{Type: "http", Method: "GET", Timeout: Duration{8 * time.Second}, TimeoutSource: "channel_default", SuppressOnRecentSuccess: boolPtr(false)}},
		{ID: "line-2", Kind: "cf", Enabled: boolPtr(true), Priority: transferPtr(7), Probe: transferProbe{Type: "http", Method: "HEAD", Timeout: Duration{8 * time.Second}, TimeoutSource: "channel_default"}},
	}
	f.Services[0].require("strip_prefix_required", "")
	f.Services[0].require("probe_path_required", "line-2")
	newAddr := freeAddress(t)
	draft := transferDraft{File: f, Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Name: transferPtr("test"), Port: transferPtr(transferPort(t, nextAdmin))}}}
	p := transferPreviewRequest(t, a, draft, rev)
	for _, code := range []string{"name_conflict", "port_conflict", "url_required", "strip_prefix_required", "probe_path_required"} {
		if !transferHasIssue(p.Services[0], code) || p.Ready {
			t.Fatalf("missing negative preview %s: %+v", code, p)
		}
	}
	draft.Choices[0].Name = transferPtr("new-service")
	draft.Choices[0].Port = transferPtr(transferPort(t, newAddr))
	draft.Choices[0].StripPrefix = "/prefix_marker"
	draft.Choices[0].Routes = []transferRouteChoice{
		{RouteID: "line-1", URL: transferPtr(newURL + "/base%2Fone")},
		{RouteID: "line-2", URL: transferPtr(newURL), ProbePath: "/health%2Fcustom"},
	}
	p = transferPreviewRequest(t, a, draft, rev)
	if !p.Ready || p.PreviewToken == "" || !strings.Contains(transferJSON(t, p), "automatic_probes_after_apply") || strings.Contains(transferJSON(t, p), "_marker") {
		t.Fatalf("unexpected preview: %+v", p)
	}
	assertPort(t, newAddr, false)
	if incoming.traffic.Load()+incoming.probes.Load() != 0 || !bytes.Equal(oldDisk, pauseRead(t, m.path)) || !bytes.Equal(oldBak, pauseRead(t, m.path+".bak")) {
		t.Fatal("preview touched listener, destination, disk, or backup")
	}

	// The pause is issued AFTER preview. It must follow the unchanged route
	// into the new generation without any transient request/probe admission.
	expectCode(t, pauseToggle(a, false), 200)
	pauseWantData(t, client, dataURL, "backup")
	start, done := make(chan struct{}), make(chan error, 2)
	go func() {
		<-start
		for i := 0; i < 24; i++ {
			if resp, err := pauseGet(client, dataURL); err != nil || resp != "backup" {
				done <- fmt.Errorf("traffic switched during transfer: %q %v", resp, err)
				return
			}
		}
		done <- nil
	}()
	go func() {
		<-start
		for i := 0; i < 12; i++ {
			m.monitor.probeAll(context.Background())
		}
		done <- nil
	}()
	close(start)
	w := transferRequest(t, a, "apply", transferApplyRequest{draft, p.PreviewToken}, rev, 200)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if w.Header().Get("ETag") == rev || primary.traffic.Load()+primary.probes.Load() != 0 {
		t.Fatal("no revision increment or paused line admitted")
	}
	pauseStatus(t, a, "primary", true, false, "backup")
	assertPort(t, newAddr, true)
	assertPort(t, nextAdmin, false)
	if m.saved.Admin.Listen != nextAdmin || m.cfg.Admin.Listen == nextAdmin || !reflect.DeepEqual(m.PendingRestart(), []string{"admin.listen", "log.file"}) || !bytes.Equal(oldDisk, pauseRead(t, m.path+".bak")) {
		t.Fatal("pending restart or prior config was lost")
	}
	c, err := Parse(pauseRead(t, m.path))
	if err != nil {
		t.Fatal(err)
	}
	u := c.Group("new-service").Upstreams
	if len(u) != 2 || u[0].IsEnabled() || u[0].PriorityValue() != 0 || u[0].FailureStatuses == nil || len(u[0].FailureStatuses) != 0 || u[1].FailureStatuses != nil ||
		resolveLinePolicy(c, u[1]).ProbeTimeout.Duration != 8*time.Second || !reflect.DeepEqual(resolveLinePolicy(c, u[1]).FailureStatuses, []int{524}) {
		t.Fatalf("persisted route policy changed: %+v", u)
	}
}

func TestTransferApplyBindingAndConcurrentWinner(t *testing.T) {
	m, a, _ := managerFixture(t)
	f := transferExample(1)
	addr1, addr2 := freeAddress(t), freeAddress(t)
	for addr2 == addr1 {
		addr2 = freeAddress(t)
	}
	makeDraft := func(n string, addr string) transferDraft {
		return transferDraft{File: f, Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Name: &n, Port: transferPtr(transferPort(t, addr))}}, AllowOrigins: true}
	}
	first, second := makeDraft("first", addr1), makeDraft("second", addr2)
	rev := m.revision()
	before := pauseRead(t, m.path)
	p1, p2 := transferPreviewRequest(t, a, first, rev), transferPreviewRequest(t, a, second, rev)
	transferRequest(t, a, "apply", transferApplyRequest{second, p1.PreviewToken}, rev, 409)
	// Also change a valid file field but not the selected destination.
	changed := makeDraft("first", addr1)
	changed.File.Services = append([]transferService(nil), f.Services...)
	changed.File.Services[0].Name = "changed-file"
	transferRequest(t, a, "apply", transferApplyRequest{changed, p1.PreviewToken}, rev, 409)
	if m.revision() != rev || !bytes.Equal(before, pauseRead(t, m.path)) {
		t.Fatal("mismatched preview mutated config")
	}
	bodies := []string{transferJSON(t, transferApplyRequest{first, p1.PreviewToken}), transferJSON(t, transferApplyRequest{second, p2.PreviewToken})}
	var wg sync.WaitGroup
	var statuses [2]int
	start := make(chan struct{})
	for i := range bodies {
		wg.Go(func() {
			<-start
			statuses[i] = configAPIRequest(a, "POST", transferAPI+"apply", bodies[i], "application/json", rev).Code
		})
	}
	close(start)
	wg.Wait()
	if statuses != [2]int{200, 412} && statuses != [2]int{412, 200} {
		t.Fatalf("expected one winner: %v", statuses)
	}
	if len(m.cfg.Groups) != 2 || !bytes.Equal(before, pauseRead(t, m.path+".bak")) {
		t.Fatal("wrong saved state")
	}
	assertPort(t, addr1, statuses[0] == 200)
	assertPort(t, addr2, statuses[1] == 200)
	transferRequest(t, a, "apply", transferApplyRequest{first, p1.PreviewToken}, m.revision(), 409)
}

func TestTransferFailuresLeaveConfigurationAndListenersUnchanged(t *testing.T) {
	m, a, cfg := managerFixture(t)
	// A busy OS socket is not part of configuration and must not make preview fail.
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	old, revision, seq := pauseRead(t, m.path), m.revision(), m.events.LastSeq()
	oldState, oldConfig := m.store.table, m.cfg
	f := transferExample(2)
	addr := freeAddress(t)
	draft := transferDraft{File: f, Choices: []transferChoice{
		{ServiceID: "service-1", Action: "add", Port: transferPtr(transferPort(t, addr))},
		{ServiceID: "service-2", Action: "add", Port: transferPtr(transferPort(t, occupied.Addr().String())), Name: transferPtr("FAIL_marker")},
	}, AllowOrigins: true}
	p := transferPreviewRequest(t, a, draft, revision)
	if !p.Ready {
		t.Fatalf("preview checked OS or rejected an ordinary service: %+v", p)
	}
	w := transferRequest(t, a, "apply", transferApplyRequest{draft, p.PreviewToken}, revision, 409)
	if strings.Contains(w.Body.String(), "FAIL_marker") || m.events.LastSeq() != seq {
		t.Fatalf("failed apply leaked event or response: %s", w.Body.String())
	}
	if _, err := os.Stat(m.path + ".bak"); !os.IsNotExist(err) {
		t.Fatal("failed listener plan wrote backup")
	}
	// Force a deterministic disk-write failure after listener preparation.
	if err := os.Mkdir(m.path+".bak", 0o700); err != nil {
		t.Fatal(err)
	}
	draft.Choices[1] = transferChoice{ServiceID: "service-2", Action: "skip"}
	p = transferPreviewRequest(t, a, draft, revision)
	transferRequest(t, a, "apply", transferApplyRequest{draft, p.PreviewToken}, revision, 500)
	if info, err := os.Stat(m.path + ".bak"); err != nil || !info.IsDir() {
		t.Fatal("failed persistence changed backup")
	}
	if m.revision() != revision || m.store.table != oldState || m.cfg != oldConfig || !bytes.Equal(old, pauseRead(t, m.path)) || m.events.LastSeq() != seq {
		t.Fatal("failed transaction changed configuration, state, or events")
	}
	assertPort(t, cfg.Groups[0].Listen, true)
	assertPort(t, addr, false)
	// Out-of-band edits are not read by preview and must be rejected by apply.
	if err := os.WriteFile(m.path, append(old, []byte("\n# external edit\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	if p = transferPreviewRequest(t, a, draft, revision); !p.Ready {
		t.Fatal("preview consulted disk")
	}
	transferRequest(t, a, "apply", transferApplyRequest{draft, p.PreviewToken}, revision, 412)
	if !bytes.HasSuffix(pauseRead(t, m.path), []byte("# external edit\n")) {
		t.Fatal("out-of-band edit overwritten")
	}
}
