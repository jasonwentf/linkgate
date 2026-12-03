package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"

	"linkgate/internal/ui"
)

func TestPanelTokenAndInstanceCookieOverHTTP(t *testing.T) {
	_, a, cfg := managerFixture(t)
	cfg.Admin.Listen = "127.0.0.1:18766"
	server := httptest.NewServer(a.Handler())
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	req, err := http.NewRequest(http.MethodGet, server.URL+"/__linkgate/ui", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Sec-Fetch-Site", "none")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("panel status = %d", resp.StatusCode)
	}
	wantCookie := "linkgate_token_18766"
	found := false
	for _, cookie := range resp.Cookies() {
		if cookie.Name == wantCookie && cookie.Value == a.Token() && cookie.HttpOnly && cookie.Path == "/__linkgate/" {
			found = true
		}
	}
	if !found {
		t.Fatalf("non-default port cookie %q was not planted", wantCookie)
	}
	resp, err = client.Get(server.URL + "/__linkgate/v1/status")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cookie-authenticated status = %d", resp.StatusCode)
	}

	legacy := &http.Cookie{Name: "linkgate_token", Value: a.Token()}
	request := httptest.NewRequest(http.MethodGet, "/__linkgate/v1/status", nil)
	request.RemoteAddr = "127.0.0.1:12345"
	request.AddCookie(legacy)
	writer := httptest.NewRecorder()
	a.Handler().ServeHTTP(writer, request)
	if writer.Code != http.StatusOK {
		t.Fatalf("legacy cookie status = %d", writer.Code)
	}
	request = httptest.NewRequest(http.MethodGet, "/__linkgate/v1/status", nil)
	request.RemoteAddr = "127.0.0.1:12345"
	request.Header.Set("Cookie", "linkgate_token_18766=stale; linkgate_token="+a.Token())
	writer = httptest.NewRecorder()
	a.Handler().ServeHTTP(writer, request)
	if writer.Code != http.StatusUnauthorized {
		t.Fatalf("stale instance cookie did not take precedence: status=%d", writer.Code)
	}
}

func TestEmptyServiceStatusIsSafeForPanelRendering(t *testing.T) {
	_, a, _ := managerFixture(t)
	listen := freeAddress(t)
	resp := adminRequest(a, http.MethodPost, "/__linkgate/v1/groups", `{"name":"empty","listen":"`+listen+`"}`)
	expectCode(t, resp, http.StatusCreated)
	resp = adminRequest(a, http.MethodGet, "/__linkgate/v1/status", "")
	expectCode(t, resp, http.StatusOK)
	var status struct {
		Groups []GroupState `json:"groups"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Groups) != 2 || status.Groups[1].Name != "empty" || status.Groups[1].Upstreams == nil {
		t.Fatalf("empty service must serialize an empty upstream array: %+v", status.Groups)
	}
	html, err := ui.IndexHTML()
	if err != nil {
		t.Fatal(err)
	}
	page := string(html)
	for _, expected := range []string{
		"const ups=g.upstreams||[];",
		"if (e.status === 401)",
		"location.port",
		"http://127.0.0.1:${port}/__linkgate/ui",
		"内核返回 HTTP ${e.status}",
		"无法连接内核：${e.message}",
	} {
		if !strings.Contains(page, expected) {
			t.Errorf("panel is missing connection/empty-state handling %q", expected)
		}
	}
}

func TestPanelReadOnlyMetadataAndStructuredConfig(t *testing.T) {
	_, a, _ := managerFixture(t)
	expectCode(t, adminRequest(a, "PUT", "/__linkgate/v1/groups", `{"name":"test","comment":"service note","strip_prefix":"/api","timeout_overrides":{"stream_idle_timeout":"75s"}}`), 200)
	expectCode(t, adminRequest(a, "PUT", "/__linkgate/v1/groups/test/upstreams", `{"name":"primary","kind":"zt","headers":{"X-Preview":"value"},"probe":{"type":"tcp_connect","timeout":"50ms"}}`), 200)

	w := adminRequest(a, "GET", "/__linkgate/v1/status", "")
	expectCode(t, w, 200)
	var st struct {
		Groups []GroupState `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	g := st.Groups[0]
	if g.Comment != "service note" || g.Protocol != "http" || g.Upstreams[0].Kind != "zt" {
		t.Fatalf("missing display metadata: %+v", g)
	}

	w = adminRequest(a, "GET", "/__linkgate/v1/config", "")
	expectCode(t, w, 200)
	var cfg struct {
		YAML   string        `json:"yaml"`
		Groups []GroupConfig `json:"groups"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.YAML == "" || len(cfg.Groups) != 1 {
		t.Fatal("config response lost YAML or structured groups")
	}
	gcfg := cfg.Groups[0]
	if gcfg.StripPrefix != "/api" || gcfg.TimeoutOverrides.StreamIdleTimeout.String() != "1m15s" || gcfg.Upstreams[0].Headers["X-Preview"] != "value" || gcfg.Upstreams[0].Probe.Type != "tcp_connect" {
		t.Fatalf("structured editor missing advanced configuration: %+v", gcfg)
	}
}
