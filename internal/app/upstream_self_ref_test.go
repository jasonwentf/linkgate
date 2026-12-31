package app

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestUpstreamSelfReferenceValidation(t *testing.T) {
	for _, tc := range []struct {
		name, listen, target string
		reject               bool
	}{
		{"exact-loopback", "127.0.0.1:8080", "http://127.0.0.1:8080/private?token=hidden", true},
		{"localhost-listen-to-v4", "localhost:8080", "http://127.0.0.1:8080", true},
		{"v4-listen-to-localhost", "127.0.0.1:8080", "http://LOCALHOST:8080", true},
		{"ipv6-listen-to-ipv6", "[::1]:8080", "http://[::1]:8080", true},
		{"ipv6-listen-to-localhost", "[::1]:8080", "http://localhost:8080", true},
		{"loopback-family-alias", "127.0.0.1:8080", "http://[::1]:8080", true},
		{"v4-wildcard-covers-loopback", "0.0.0.0:8080", "http://127.0.0.1:8080", true},
		{"v6-wildcard-covers-ipv6-loopback", "[::]:8080", "http://[::1]:8080", true},
		{"empty-host-wildcard-covers-loopback", ":8080", "http://127.0.0.1:8080", true},
		{"http-default-port", "127.0.0.1:80", "http://127.0.0.1", true},
		{"https-default-port", "127.0.0.1:443", "https://localhost", true},
		{"ipv6-expanded-default-port", "[::1]:443", "https://[0:0:0:0:0:0:0:1]", true},
		{"canonical-host-case-and-dot", "Example.COM:8080", "http://example.com.:8080", true},
		{"ipv4-mapped-ipv6", "[::ffff:127.0.0.1]:8080", "http://127.0.0.1:8080", true},
		{"same-hostname-static", "stable.invalid:8080", "http://stable.invalid:8080", true},
		{"v4-wildcard-destination", "0.0.0.0:8080", "http://0.0.0.0:8080", true},
		{"explicit-same-rfc-bind", "192.0.2.10:8080", "http://192.0.2.10:8080", true},
		{"v6-explicit-same-rfc-bind", "[2001:db8::10]:8080", "http://[2001:db8::10]:8080", true},
		{"cross-port-allowed", "127.0.0.1:8080", "http://127.0.0.1:8081", false},
		{"cross-port-default-mismatch", "127.0.0.1:8080", "http://127.0.0.1", false},
		{"default-scheme-mismatch", "127.0.0.1:80", "https://127.0.0.1", false},
		{"different-host-same-port", "127.0.0.1:8080", "http://upstream.invalid:8080", false},
		{"v4-wildcard-not-v6-loopback", "0.0.0.0:8080", "http://[::1]:8080", false},
		{"v4-wildcard-remote-rfc-same-port", "0.0.0.0:8080", "http://192.0.2.10:8080", false},
		{"empty-wildcard-remote-rfc-same-port", ":8080", "http://198.51.100.20:8080", false},
		{"v6-wildcard-remote-rfc-same-port", "[::]:8080", "http://[2001:db8::10]:8080", false},
		{"explicit-different-rfc-host", "192.0.2.10:8080", "http://192.0.2.11:8080", false},
		{"v6-explicit-different-rfc-host", "[2001:db8::10]:8080", "http://[2001:db8::11]:8080", false},
		{"different-v4-address", "127.0.0.1:8080", "http://192.0.2.10:8080", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig(UpstreamConfig{Name: "primary", URL: tc.target})
			cfg.Groups[0].Listen = tc.listen
			err := cfg.Validate()
			if tc.reject {
				if err == nil || !strings.Contains(err.Error(), "自指") {
					t.Fatalf("Validate error = %v, want self-reference rejection", err)
				}
				for _, secret := range []string{"http://", "https://", "/private", "token=hidden", "127.0.0.1", "LOCALHOST"} {
					if strings.Contains(err.Error(), secret) {
						t.Fatalf("self-reference error echoed URL/address %q: %v", secret, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("legitimate forwarding rejected: %v", err)
			}
		})
	}
}

func TestUpstreamSelfReferenceModes(t *testing.T) {
	for _, mode := range []string{"", "legacy", pathModeSegments} {
		t.Run("mode-"+mode, func(t *testing.T) {
			self := testConfig(UpstreamConfig{Name: "primary", URL: "http://127.0.0.1:8080"})
			self.Groups[0].Listen, self.Groups[0].PathMode = "127.0.0.1:8080", mode
			if err := self.Validate(); err == nil || !strings.Contains(err.Error(), "自指") {
				t.Fatalf("self-reference in %q mode = %v", mode, err)
			}
			cross := testConfig(UpstreamConfig{Name: "primary", URL: "http://127.0.0.1:8081"})
			cross.Groups[0].Listen, cross.Groups[0].PathMode = "127.0.0.1:8080", mode
			if err := cross.Validate(); err != nil {
				t.Fatalf("cross-port rejected in %q mode: %v", mode, err)
			}
		})
	}
}

func optionalFile(t *testing.T, path string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

func TestSelfReferenceCreatePreviewAndAddedLineNoDiskChanges(t *testing.T) {
	m, a, _ := managerFixture(t)
	base := getRevisionSnapshot(t, a)
	diskBefore := readRevisionFile(t, m.path)
	backupBefore, backupExistsBefore := optionalFile(t, m.path+".bak")
	groupBefore := m.cfg.Group("test")
	lineCount := len(groupBefore.Upstreams)
	addr := freeAddress(t)
	selfURL := "http://" + addr

	// Preview and full-YAML commit reject the same new service.
	candidate, err := Parse([]byte(base.YAML))
	if err != nil {
		t.Fatal(err)
	}
	candidate.Groups = append(candidate.Groups, GroupConfig{
		Name: "self-create", Listen: addr,
		Upstreams: []UpstreamConfig{{Name: "line", URL: selfURL}},
	})
	raw, err := candidate.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	preview := configAPIRequest(a, "POST", revisionAPI+"/config/preview", string(raw), "application/yaml", base.Revision)
	expectCode(t, preview, http.StatusBadRequest)
	if strings.Contains(preview.Body.String(), selfURL) {
		t.Fatalf("preview error echoed URL: %s", preview.Body.String())
	}
	expectCode(t, configAPIRequest(a, "PUT", revisionAPI+"/config", string(raw), "application/yaml", base.Revision), http.StatusBadRequest)

	// New service via structured CRUD is rejected before any listener is bound.
	createBody, _ := json.Marshal(map[string]any{
		"name": "self-create", "listen": addr,
		"upstreams": []map[string]string{{"name": "line", "url": selfURL}},
	})
	expectCode(t, adminRequest(a, http.MethodPost, revisionAPI+"/groups", string(createBody)), http.StatusBadRequest)
	assertPort(t, addr, false)

	// Adding a self-reference line to an existing group is rejected too.
	_, port, err := net.SplitHostPort(groupBefore.Listen)
	if err != nil {
		t.Fatal(err)
	}
	addBody, _ := json.Marshal(map[string]string{"name": "self-line", "url": "http://localhost:" + port})
	add := adminRequest(a, http.MethodPost, revisionAPI+"/groups/test/upstreams", string(addBody))
	expectCode(t, add, http.StatusBadRequest)
	if strings.Contains(add.Body.String(), "localhost:"+port) || strings.Contains(add.Body.String(), "http://") {
		t.Fatalf("added-line error echoed URL: %s", add.Body.String())
	}
	if len(groupBefore.Upstreams) != lineCount || groupBefore.Upstreams[len(groupBefore.Upstreams)-1].Name == "self-line" {
		t.Fatal("rejected line mutated runtime configuration")
	}

	after := getRevisionSnapshot(t, a)
	backupAfter, backupExistsAfter := optionalFile(t, m.path+".bak")
	if after.Revision != base.Revision || readRevisionFile(t, m.path) != diskBefore ||
		backupExistsAfter != backupExistsBefore || backupAfter != backupBefore ||
		len(after.Groups) != len(base.Groups) || a.cfg.Group("self-create") != nil {
		t.Fatal("rejected self-reference changed disk, backup, revision, or status")
	}
}
