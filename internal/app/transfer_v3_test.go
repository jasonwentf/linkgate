package app

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestTransferV3OriginConsentIsExplicitAndBound(t *testing.T) {
	m, a, _ := managerFixture(t)
	f := transferExample(2)
	f.Services[0].Routes[0].Origin = "https://FILE_marker.invalid:9443"
	f.Services[1].Name, f.Services[1].Port = "SKIP_marker", 16444
	f.Services[1].Routes[0].Origin = "https://SKIP_marker.invalid"
	addr := freeAddress(t)
	d := transferDraft{File: f, Choices: []transferChoice{{ServiceID: "service-1", Action: "add", Port: transferPtr(transferPort(t, addr))}}}
	rev := m.revision()
	old := pauseRead(t, m.path)
	p := transferPreviewRequest(t, a, d, rev)
	if p.Ready || !transferHasIssue(p.Services[0], "url_required") || strings.Contains(transferJSON(t, p), "_marker") || len(p.Services[1].Routes) != 0 {
		t.Fatalf("untrusted or skipped address leaked: %+v", p)
	}
	d.AllowOrigins = true
	p = transferPreviewRequest(t, a, d, rev)
	if !p.Ready || p.Services[0].Routes[0] != (transferRoutePreview{"line-1", "https://FILE_marker.invalid:9443", "file"}) || strings.Contains(transferJSON(t, p), "SKIP_marker") {
		t.Fatalf("incorrect authorized origins: %+v", p)
	}
	d.AllowOrigins = false
	w := transferRequest(t, a, "apply", transferApplyRequest{d, p.PreviewToken}, rev, 409)
	if !strings.Contains(w.Body.String(), "preview_mismatch") || !bytes.Equal(old, pauseRead(t, m.path)) {
		t.Fatal("changed trust applied an old preview")
	}
	d.Choices[0].Routes = []transferRouteChoice{{RouteID: "line-1", URL: transferPtr("http://127.0.0.1:1/PATH_marker")}}
	p = transferPreviewRequest(t, a, d, rev)
	if !p.Ready || p.Services[0].Routes[0] != (transferRoutePreview{"line-1", "http://127.0.0.1:1", "manual"}) || strings.Contains(transferJSON(t, p), "_marker") {
		t.Fatalf("manual origin or privacy wrong: %+v", p)
	}
	d.AllowOrigins = true
	p = transferPreviewRequest(t, a, d, rev)
	if !p.Ready || p.Services[0].Routes[0].URLSource != "manual" || strings.Contains(transferJSON(t, p), "_marker") {
		t.Fatalf("file origin overrode manual address: %+v", p)
	}
	f.Services[0].require("url_required", "line-1")
	d.Choices[0].Routes = nil
	blocked := transferPreviewRequest(t, a, d, rev)
	if blocked.Ready || !transferHasIssue(blocked.Services[0], "url_required") || strings.Contains(transferJSON(t, blocked), "_marker") {
		t.Fatalf("origin filled a missing full URL: %+v", blocked)
	}
	d.Choices[0].Routes = []transferRouteChoice{{RouteID: "line-1", URL: transferPtr("http://127.0.0.1:1/PATH_marker")}}
	p = transferPreviewRequest(t, a, d, rev)
	transferRequest(t, a, "apply", transferApplyRequest{d, p.PreviewToken}, rev, 200)
	if got := m.cfg.Group("service-1").Upstreams[0].URL; got != "http://127.0.0.1:1/PATH_marker" {
		t.Fatalf("wrong effective URL: %q", got)
	}
}

func TestTransferV3RetainedOriginRequiresOmittedBasePath(t *testing.T) {
	const origin = "https://MiXeD.invalid:443"
	const fullURL = origin + "/BaSe%2FPath"
	for _, tc := range []struct {
		name, mode, exportedURL, manualURL, issue string
		keepOrigin, allowOrigins                  bool
	}{
		{name: "bare without consent", mode: "personal", exportedURL: fullURL, manualURL: origin, keepOrigin: true, issue: "url_required"},
		{name: "root with consent", mode: "personal", exportedURL: fullURL, manualURL: origin + "/", keepOrigin: true, allowOrigins: true, issue: "url_required"},
		{name: "no manual URL with consent", mode: "personal", exportedURL: fullURL, keepOrigin: true, allowOrigins: true, issue: "url_required"},
		{name: "manual spelling preserved", mode: "personal", exportedURL: fullURL, manualURL: fullURL, keepOrigin: true},
		{name: "encoded slash is not root", mode: "personal", exportedURL: fullURL, manualURL: origin + "/%2F", keepOrigin: true, allowOrigins: true},
		{name: "personal without origin", mode: "personal", exportedURL: origin, manualURL: origin},
		{name: "template bare host", mode: "template", exportedURL: origin, manualURL: origin},
		{name: "authorized file origin", mode: "personal", exportedURL: origin + "/", keepOrigin: true, allowOrigins: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, a, _ := managerFixture(t)
			source := testConfig(UpstreamConfig{Name: "route", URL: tc.exportedURL})
			source.Groups[0].PathMode = pathModeSegments
			f, err := makeTransferFile(source, transferExportRequest{Mode: tc.mode, All: true, Keep: transferKeep{Origins: tc.keepOrigin}})
			if err != nil {
				t.Fatal(err)
			}
			if tc.keepOrigin && f.Services[0].Routes[0].Origin != origin {
				t.Fatal("export changed origin spelling")
			}
			choice := transferChoice{ServiceID: "service-1", Action: "add", Port: transferPtr(transferPort(t, freeAddress(t)))}
			if tc.manualURL != "" {
				choice.Routes = []transferRouteChoice{{RouteID: "line-1", URL: transferPtr(tc.manualURL)}}
			}
			d := transferDraft{File: f, Choices: []transferChoice{choice}, AllowOrigins: tc.allowOrigins}
			rev := m.revision()
			p := transferPreviewRequest(t, a, d, rev)
			if tc.issue != "" {
				row := p.Services[0]
				if p.Ready || p.PreviewToken != "" || len(row.Issues) != 1 || row.Issues[0] != (transferIssue{tc.issue, "line-1"}) ||
					row.Routes[0] != (transferRoutePreview{RouteID: "line-1"}) {
					t.Fatalf("unexpected blocked preview: %+v", p)
				}
				// Supply the fixture's matching draft MAC to exercise the apply
				// revalidation rather than only its missing-token rejection.
				old := pauseRead(t, m.path)
				token := m.transferDraftMAC(rev, d) + "." + m.transferPauseMAC("", nil, nil)
				w := transferRequest(t, a, "apply", transferApplyRequest{d, token}, rev, 409)
				if strings.TrimSpace(w.Body.String()) != `{"error":"preview_not_ready"}` || !bytes.Equal(old, pauseRead(t, m.path)) || m.revision() != rev {
					t.Fatalf("unexpected apply result: %s", w.Body.String())
				}
				return
			}
			wantURL, wantSource := tc.manualURL, "manual"
			if wantURL == "" {
				wantURL, wantSource = origin, "file"
			}
			if !p.Ready || p.Services[0].Routes[0] != (transferRoutePreview{"line-1", origin, wantSource}) {
				t.Fatalf("unexpected ready preview: %+v", p)
			}
			transferRequest(t, a, "apply", transferApplyRequest{d, p.PreviewToken}, rev, 200)
			if live, saved := m.cfg.Group("service-1").Upstreams[0].URL, m.saved.Group("service-1").Upstreams[0].URL; live != wantURL || saved != wantURL {
				t.Fatalf("URL changed: live=%q saved=%q want=%q", live, saved, wantURL)
			}
		})
	}
}

func TestTransferV3RejectsNewLocalCyclesWithoutDisclosingOrChangingOld(t *testing.T) {
	m, a, _ := managerFixture(t)
	first, second, other := freeAddress(t), freeAddress(t), freeAddress(t)
	for first == second || first == other || second == other {
		second, other = freeAddress(t), freeAddress(t)
	}
	p1, p2 := transferPort(t, first), transferPort(t, second)
	if err := m.Mutate(func(c *Config) error {
		c.Groups[0].Name = "LOCAL_marker"
		// A pre-existing one-way edge would complete a cycle if the newly added
		// listener goes back to LOCAL. This is allowed before transfer.
		c.Groups[0].Upstreams[0].URL = "http://" + first + "/OLDPATH_marker"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old, bak := pauseRead(t, m.path), pauseRead(t, m.path+".bak")
	rev := m.revision()
	f := transferExample(2)
	makeChoice := func(id string, port int, url string) transferChoice {
		return transferChoice{ServiceID: id, Action: "add", Port: &port, Routes: []transferRouteChoice{{RouteID: "line-1", URL: &url}}}
	}
	for _, tc := range []struct {
		name    string
		choices []transferChoice
		blocked int
	}{
		{"single", []transferChoice{makeChoice("service-1", p1, fmt.Sprintf("https://LOCALHOST.:%d/path", p1))}, 1},
		{"two additions", []transferChoice{makeChoice("service-1", p1, fmt.Sprintf("http://[::1]:%d", p2)), makeChoice("service-2", p2, "http://"+first)}, 2},
		{"via existing", []transferChoice{makeChoice("service-1", p1, "http://"+m.cfg.Groups[0].Listen)}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := transferDraft{File: f, Choices: tc.choices}
			p := transferPreviewRequest(t, a, d, rev)
			if p.Ready || p.PreviewToken != "" || strings.Contains(transferJSON(t, p), "_marker") {
				t.Fatalf("loop or leaked old configuration: %+v", p)
			}
			n := 0
			for _, service := range p.Services {
				for _, issue := range service.Issues {
					if issue == (transferIssue{"local_forwarding_loop", "line-1"}) {
						n++
					}
				}
				if len(service.Issues) != 0 && service.Routes[0].Origin != "" {
					t.Fatal("blocked address displayed")
				}
			}
			if n != tc.blocked {
				t.Fatalf("wrong loop issues: %+v", p)
			}
			transferRequest(t, a, "apply", transferApplyRequest{d, ""}, rev, 409)
		})
	}
	if !bytes.Equal(old, pauseRead(t, m.path)) || !bytes.Equal(bak, pauseRead(t, m.path+".bak")) || m.revision() != rev {
		t.Fatal("cyclic draft changed configuration")
	}
	assertPort(t, first, false)
	assertPort(t, second, false)
	// One-way local chaining is not a cycle. Different DNS names are never resolved.
	d := transferDraft{File: f, Choices: []transferChoice{makeChoice("service-1", p1, "http://"+second), makeChoice("service-2", p2, "http://unresolved.invalid:"+fmt.Sprint(transferPort(t, other)))}}
	if p := transferPreviewRequest(t, a, d, rev); !p.Ready {
		t.Fatalf("acyclic chain rejected: %+v", p)
	}
}

func TestTransferV3PreviewReservesFinalApplyEnvelope(t *testing.T) {
	m, a, _ := managerFixture(t)
	f := transferExample(5)
	d := transferDraft{File: f}
	// Valid URL field sizes, service and route counts. Use padding on the final
	// URL to hit the body boundary precisely without invalid file values.
	for i := range f.Services {
		s := &f.Services[i]
		s.Routes = nil
		// Keep ports distinct without binding any of the preview choices.
		port := 12000 + i
		for port == transferPort(t, m.cfg.Groups[0].Listen) || port == transferPort(t, m.cfg.Admin.Listen) {
			port += 10
		}
		c := transferChoice{ServiceID: s.ID, Action: "add", Port: &port}
		for j := 1; j <= 50; j++ {
			r := transferExample(1).Services[0].Routes[0]
			r.ID = fmt.Sprintf("line-%d", j)
			r.Origin = ""
			s.Routes = append(s.Routes, r)
			c.Routes = append(c.Routes, transferRouteChoice{RouteID: r.ID, URL: transferPtr("http://127.0.0.1:1/")})
		}
		d.Choices = append(d.Choices, c)
	}
	token := strings.Repeat("A", 43) + "." + strings.Repeat("A", 43)
	empty := len(transferJSON(t, transferApplyRequest{d, token}))
	remaining := transferMaxBytes - empty
	for i := range d.Choices {
		for j := range d.Choices[i].Routes {
			u := d.Choices[i].Routes[j].URL
			extra := min(4096-len(*u), remaining)
			*u += strings.Repeat("a", extra)
			remaining -= extra
		}
	}
	if remaining != 0 || len(transferJSON(t, transferApplyRequest{d, token})) != transferMaxBytes {
		t.Fatal("fixture does not hit the exact size limit")
	}
	rev := m.revision()
	p := transferPreviewRequest(t, a, d, rev)
	if !p.Ready || len(p.PreviewToken) != len(token) || len(transferJSON(t, transferApplyRequest{d, p.PreviewToken})) != transferMaxBytes {
		t.Fatalf("exactly sized envelope not available: ready=%t", p.Ready)
	}
	// Remove the apply token so preview is still under its raw limit, but
	// adding the credential back would put it one byte over.
	outer := &d.Choices[len(d.Choices)-1].Routes[49]
	*outer.URL += "a"
	if len(transferJSON(t, d)) >= transferMaxBytes {
		t.Fatal("preview fixture is already oversized")
	}
	w := transferRequest(t, a, "preview", d, rev, 413)
	if !strings.Contains(w.Body.String(), "transfer_limit") || strings.Contains(w.Body.String(), p.PreviewToken) {
		t.Fatalf("unexpected limit response: %s", w.Body.String())
	}
}
