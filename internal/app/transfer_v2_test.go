package app

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

func TestTransferV2ExportRejectsStaleSameName(t *testing.T) {
	m, a, _ := managerFixture(t)
	status := adminRequest(a, "GET", "/__linkgate/v1/status", "")
	var view struct{ Revision string }
	if err := json.Unmarshal(status.Body.Bytes(), &view); err != nil || view.Revision == "" {
		t.Fatal("missing status revision", err)
	}
	request := transferExportRequest{Mode: "personal", Services: []string{"test"}, Keep: transferKeep{Origins: true}}
	transferRequest(t, a, "export", request, "", 428)
	if err := m.Mutate(func(c *Config) error {
		c.Groups[0].Upstreams[0].URL = "https://REPLACEMENT_marker.invalid"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := transferRequest(t, a, "export", request, view.Revision, 412)
	if strings.Contains(w.Body.String(), "REPLACEMENT_marker") || strings.Contains(w.Body.String(), `"file"`) {
		t.Fatal("stale selection returned the replacement target")
	}
	w = transferRequest(t, a, "export", request, m.revision(), 200)
	if !strings.Contains(w.Body.String(), "REPLACEMENT_marker") || w.Header().Get("ETag") != m.revision() {
		t.Fatal("current selection did not return its own generation")
	}
}

func TestTransferV2PausedTargetsBlockAcrossNamesAndDuringApply(t *testing.T) {
	m, a, _ := managerFixture(t)
	if err := m.Mutate(func(c *Config) error {
		c.Groups[0].Name = "EXISTING_marker"
		c.Groups[0].Upstreams[0].Name = "OLDLINE_marker"
		c.Groups[0].Upstreams[0].URL = "https://Paused-Host.invalid.:0443/old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	base, old := m.revision(), pauseRead(t, m.path)
	bak := pauseRead(t, m.path+".bak")
	addr := freeAddress(t)
	f := transferExample(1)
	f.Services[0].Routes[0].Origin = "https://paused-host.invalid"
	d := transferDraft{File: f, Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Name: transferPtr("renamed-service"), Port: transferPtr(transferPort(t, addr)),
		Routes: []transferRouteChoice{{RouteID: "line-1", Name: transferPtr("renamed-line"), URL: transferPtr("https://paused-host.invalid/new")}}}}, AllowOrigins: true}
	pause := func(yes bool) {
		value := "true"
		if yes {
			value = "false"
		}
		expectCode(t, adminRequest(a, "POST", "/__linkgate/v1/toggle?group=EXISTING_marker&upstream=OLDLINE_marker&enabled="+value, ""), 200)
	}
	p := transferPreviewRequest(t, a, d, base)
	if !p.Ready {
		t.Fatalf("should allow live target: %+v", p)
	}
	pause(true)
	w := transferRequest(t, a, "apply", transferApplyRequest{d, p.PreviewToken}, base, 409)
	if !strings.Contains(w.Body.String(), "preview_pause_changed") || strings.Contains(w.Body.String(), "_marker") {
		t.Fatal(w.Body.String())
	}
	blocked := transferPreviewRequest(t, a, d, base)
	if blocked.Ready || blocked.PreviewToken != "" || len(blocked.Services[0].Issues) != 1 || blocked.Services[0].Issues[0] != (transferIssue{"paused_target_conflict", "line-1"}) {
		t.Fatalf("same target bypassed via host spelling/path/rename: %+v", blocked)
	}
	if seen := transferJSON(t, blocked); strings.Contains(seen, "_marker") || strings.Contains(seen, "paused-host") {
		t.Fatal("blocking preview disclosed the destination source")
	}
	pause(false)
	// Even a pause/resume with the same final state invalidates this target's token.
	w = transferRequest(t, a, "apply", transferApplyRequest{d, p.PreviewToken}, base, 409)
	if !strings.Contains(w.Body.String(), "preview_pause_changed") {
		t.Fatal(w.Body.String())
	}
	if m.revision() != base || !bytes.Equal(old, pauseRead(t, m.path)) || !bytes.Equal(bak, pauseRead(t, m.path+".bak")) {
		t.Fatal("blocked apply changed accepted configuration")
	}
	assertPort(t, addr, false)
	p = transferPreviewRequest(t, a, d, base)
	if !p.Ready {
		t.Fatal("explicit resume and re-preview did not permit migration")
	}
	transferRequest(t, a, "apply", transferApplyRequest{d, p.PreviewToken}, base, 200)
}

func TestTransferV2RechecksPauseAfterSocketPreparation(t *testing.T) {
	m, a, _ := managerFixture(t)
	if err := m.Mutate(func(c *Config) error {
		c.Groups[0].Upstreams[0].URL = "http://localhost:1/old"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	addr := freeAddress(t)
	rev := m.revision()
	d := transferDraft{File: transferExample(1), Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Port: transferPtr(transferPort(t, addr))}}, AllowOrigins: true}
	p := transferPreviewRequest(t, a, d, rev)
	if !p.Ready {
		t.Fatalf("ordinary destination blocked: %+v", p)
	}
	oldDisk, oldBak := pauseRead(t, m.path), pauseRead(t, m.path+".bak")
	m.gate.Lock() // stop just before disk commit; runtime toggle uses the same gate
	locked := true
	defer func() {
		if locked {
			m.gate.Unlock()
		}
	}()
	type response struct {
		status int
		body   string
	}
	done := make(chan response, 1)
	body := transferJSON(t, transferApplyRequest{d, p.PreviewToken})
	go func() {
		w := configAPIRequest(a, "POST", transferAPI+"apply", body, "application/json", rev)
		done <- response{w.Code, w.Body.String()}
	}()
	deadline := time.Now().Add(4 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", addr, 15*time.Millisecond)
		if err == nil {
			conn.Close()
			break // new socket reserved, not serving; first pause check has passed
		}
		if time.Now().After(deadline) {
			t.Fatal("apply did not reach listener preparation")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if m.store.SetEnabled("test", "primary", false) != toggleOK {
		t.Fatal("could not pause existing target")
	}
	locked = false
	m.gate.Unlock()
	select {
	case w := <-done:
		if w.status != 409 || !strings.Contains(w.body, "preview_pause_changed") {
			t.Fatalf("precommit pause not detected: %+v", w)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("apply did not finish")
	}
	if !bytes.Equal(oldDisk, pauseRead(t, m.path)) || !bytes.Equal(oldBak, pauseRead(t, m.path+".bak")) {
		t.Fatal("precommit rejection changed disk or backup")
	}
	assertPort(t, addr, false)
}

func TestTransferV2TemplatePoliciesRoundTripAndNoNumericFingerprint(t *testing.T) {
	source, a, _ := managerFixture(t)
	upstream, hits := pauseUpstream(t, "v2-route")
	if err := source.Mutate(func(c *Config) error {
		g := &c.Groups[0]
		g.TimeoutOverrides.ResponseHeaderTimeout = Duration{900 * time.Second}
		g.Upstreams = []UpstreamConfig{
			{Name: "standard", URL: upstream, Priority: transferPtr(115177), Kind: "direct", Enabled: boolPtr(true)},
			{Name: "cf-small", URL: upstream, Priority: transferPtr(62523), Kind: "cf", Enabled: boolPtr(false), MaxBodyBytes: 2 << 20, FailureStatuses: failureStatuses{}},
			{Name: "cf-default", URL: upstream, Priority: transferPtr(62523), Kind: "cf", Enabled: boolPtr(false)},
		}
		c.Groups = append(c.Groups, GroupConfig{Name: "nonstandard", Listen: freeAddress(t), TimeoutOverrides: HTTPConfig{StreamIdleTimeout: Duration{97 * time.Second}},
			Upstreams: []UpstreamConfig{{Name: "custom", URL: upstream, Priority: transferPtr(-81921), MaxBodyBytes: 91284331, FailureStatuses: failureStatuses{519},
				Probe: ProbeConfig{Timeout: Duration{299 * time.Millisecond}, ExpectStatus: 538}}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w := transferRequest(t, a, "export", map[string]any{"all": true}, source.revision(), 200)
	for _, forbidden := range []string{`"priority"`, `"timeout"`, `"max_body_bytes"`, `"failure_statuses"`, `"expect_status"`, `"http":`, "115177", "62523", "81921", "91284331", "299ms", "97s", "519", "538", "2097152"} {
		if strings.Contains(w.Body.String(), forbidden) {
			t.Fatalf("template retained numeric policy fingerprint %q: %s", forbidden, w.Body.String())
		}
	}
	var envelope struct{ File transferFile }
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	f := envelope.File
	first := f.Services[0]
	if first.Policy.ResponseHeader != "extended" || first.Routes[0].Policy.Body != "small" || first.Routes[0].Policy.Failure != "none" ||
		first.Routes[1].Kind != "cf" || first.Routes[1].Policy.Failure != "channel_default" || first.Routes[2].Kind != "direct" {
		t.Fatalf("standard policy or stable relative priority lost: %+v", first)
	}
	target, b, _ := managerFixture(t)
	addr := freeAddress(t)
	d := transferDraft{File: f, Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Port: transferPtr(transferPort(t, addr)), Routes: []transferRouteChoice{
		{RouteID: "line-1", URL: &upstream}, {RouteID: "line-2", URL: &upstream}, {RouteID: "line-3", URL: &upstream},
	}}, {ServiceID: "service-2", Action: "add"}}, AllowOrigins: true}
	rev := target.revision()
	p := transferPreviewRequest(t, b, d, rev)
	for _, expected := range []string{"custom_service_policy_unsupported", "custom_route_policy_unsupported", "custom_probe_policy_unsupported"} {
		if p.Ready || !transferHasIssue(p.Services[1], expected) {
			t.Fatalf("custom anonymous policy not blocked: %+v", p)
		}
	}
	d.Choices = d.Choices[:1]
	p = transferPreviewRequest(t, b, d, rev)
	if !p.Ready || hits.traffic.Load()+hits.probes.Load() != 0 {
		t.Fatalf("ordinary migration was blocked or preview contacted origin: %+v", p)
	}
	transferRequest(t, b, "apply", transferApplyRequest{d, p.PreviewToken}, rev, 200)
	g := target.cfg.Group("service-1")
	if g == nil || len(g.Upstreams) != 3 || g.Upstreams[0].PriorityValue() != 10 || g.Upstreams[1].PriorityValue() != 20 || g.Upstreams[2].PriorityValue() != 30 ||
		g.Upstreams[0].MaxBodyBytes != 2<<20 || g.Upstreams[0].FailureStatuses == nil || g.Upstreams[1].FailureStatuses != nil ||
		resolveLinePolicy(target.cfg, g.Upstreams[1]).ProbeTimeout.Duration != 8*time.Second {
		t.Fatalf("wrong applied template policy: %+v", g)
	}
	client, _ := pauseClient(t, target)
	pauseWantData(t, client, "http://"+addr+"/data", "v2-route")
}

func TestTransferV2NeverListensWithZeroEnabledRoutes(t *testing.T) {
	m, a, _ := managerFixture(t)
	addr := freeAddress(t)
	rev := m.revision()
	old := pauseRead(t, m.path)
	f := transferExample(1)
	for _, routes := range [][]transferRoute{{}, f.Services[0].Routes} {
		f.Services[0].Routes = routes
		if len(routes) > 0 {
			routes[0].Enabled = boolPtr(false)
		}
		d := transferDraft{File: f, Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Port: transferPtr(transferPort(t, addr))}}, AllowOrigins: true}
		p := transferPreviewRequest(t, a, d, rev)
		if p.Ready || p.PreviewToken != "" || !transferHasIssue(p.Services[0], "no_enabled_routes") {
			t.Fatalf("empty or fully disabled service could be applied: %+v", p)
		}
		transferRequest(t, a, "apply", transferApplyRequest{d, ""}, rev, 409)
		assertPort(t, addr, false)
	}
	if m.revision() != rev || !bytes.Equal(old, pauseRead(t, m.path)) {
		t.Fatal("blocked empty service changed accepted configuration")
	}
}
