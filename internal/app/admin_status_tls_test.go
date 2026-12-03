package app

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

func TestStatusTLSVerificationFollowsReloadGeneration(t *testing.T) {
	m, admin, _ := managerFixture(t)
	status := func(wantInsecure bool, wantFailed uint64) {
		t.Helper()
		w := adminRequest(admin, http.MethodGet, "/__linkgate/v1/status", "")
		expectCode(t, w, http.StatusOK)
		var snapshot struct {
			Groups []struct {
				Upstreams []struct {
					Name           string `json:"name"`
					Insecure       *bool  `json:"tls_insecure_skip_verify"`
					RequestsFailed uint64 `json:"requests_failed"`
				} `json:"upstreams"`
			} `json:"groups"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &snapshot); err != nil {
			t.Fatal(err)
		}
		if len(snapshot.Groups) != 1 || len(snapshot.Groups[0].Upstreams) != 1 {
			t.Fatalf("unexpected snapshot size: %+v", snapshot.Groups)
		}
		u := snapshot.Groups[0].Upstreams[0]
		if u.Name != "primary" || u.Insecure == nil || *u.Insecure != wantInsecure || u.RequestsFailed != wantFailed {
			t.Fatalf("unexpected route snapshot: %s", w.Body.String())
		}
	}
	reload := func(insecure bool) {
		t.Helper()
		raw, err := m.cfg.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		next, err := Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		u := &next.Groups[0].Upstreams[0]
		u.URL = "https://upstream.invalid"
		u.TLSInsecureSkipVerify = insecure
		raw, err = next.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(m.path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := m.Reload(); err != nil {
			t.Fatal(err)
		}
	}

	status(false, 0)
	reload(true)
	m.store.RecordFailure(m.cfg, "test", "primary", "test failure", 0)
	status(true, 1)
	reload(false) // TLS profile alone changes identity and clears old observations.
	status(false, 0)
}
