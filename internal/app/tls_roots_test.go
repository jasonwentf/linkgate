package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const malformedCAPEM = "-----BEGIN CERTIFICATE-----\n!not-base64!\n-----END CERTIFICATE-----\n"

func writeCAFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestTLSCABundleRequiresEveryBlockAndBoundsInput(t *testing.T) {
	ca, caKey, caPEM := makeTestCA(t)
	leaf, _ := makeTestLeaf(t, ca, caKey)
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"invalid base64 before valid CA", append([]byte(malformedCAPEM), caPEM...), "invalid PEM"},
		{"unclosed block before valid CA", append([]byte("-----BEGIN CERTIFICATE-----\nAAAA\n"), caPEM...), "invalid PEM"},
		{"invalid DER before valid CA", append([]byte("-----BEGIN CERTIFICATE-----\nAA==\n-----END CERTIFICATE-----\n"), caPEM...), "invalid certificate"},
		{"non CA before valid CA", bytes.Join([][]byte{leaf, caPEM}, nil), "non-CA"},
		{"trailing garbage", append(bytes.Clone(caPEM), []byte("not a certificate")...), "invalid PEM"},
		{"empty", []byte{}, "empty"},
		{"whitespace only", []byte(" \n\t\r\n"), "empty"},
		{"oversized valid PEM", append(bytes.Clone(caPEM), bytes.Repeat([]byte(" "), maxTLSCABundleSize-len(caPEM)+1)...), "exceeds 1 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "route-ca.pem")
			writeCAFixture(t, path, tc.data)
			roots, fingerprint, err := loadTLSRoots(path)
			if err == nil || !strings.Contains(err.Error(), tc.want) || roots != nil || fingerprint != "" {
				t.Fatalf("bundle load returned roots=%v fingerprint=%q err=%v; want rejection containing %q", roots != nil, fingerprint, err, tc.want)
			}
		})
	}
	if _, _, err := loadTLSRoots(dir); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("directory bundle error = %v", err)
	}

	_, _, otherPEM := makeTestCA(t)
	valid := bytes.Join([][]byte{[]byte("\r\n"), bytes.ReplaceAll(caPEM, []byte("\n"), []byte("\r\n")), bytes.TrimSpace(otherPEM)}, []byte("\r\n"))
	path := filepath.Join(dir, "multiple-ca.pem")
	writeCAFixture(t, path, valid)
	if roots, fingerprint, err := loadTLSRoots(path); roots == nil || fingerprint == "" || err != nil {
		t.Fatalf("valid multi-CA bundle returned roots=%v fingerprint=%q err=%v", roots != nil, fingerprint, err)
	}
}

func TestStructuredCAPathCanBeRepairedAfterMove(t *testing.T) {
	ca, caKey, caPEM := makeTestCA(t)
	leaf, leafKey := makeTestLeaf(t, ca, caKey)
	cert, err := tls.X509KeyPair(leaf, leafKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "trusted")
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	// Require a fresh upstream handshake on each forwarding request.
	server.Config.SetKeepAlivesEnabled(false)
	server.StartTLS()
	defer server.Close()

	for _, staged := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart_staged=%t", staged), func(t *testing.T) {
			m, a, _ := managerFixture(t)
			path := "/__linkgate/v1/groups/test/upstreams"
			oldPath := filepath.Join(t.TempDir(), "old-ca.pem")
			newPath := filepath.Join(t.TempDir(), "new-ca.pem")
			writeCAFixture(t, oldPath, caPEM)
			expectCode(t, adminRequest(a, http.MethodPut, path, fmt.Sprintf(`{"name":"primary","url":%q,"tls_server_name":"route.test","tls_ca_file":%q}`, server.URL, oldPath)), http.StatusOK)
			if staged {
				expectCode(t, adminRequest(a, http.MethodPut, "/__linkgate/v1/settings", `{"log":{"format":"json"}}`), http.StatusOK)
			}

			assertServing := func() {
				t.Helper()
				cfg := m.cfg
				group := cfg.Group("test")
				probe := (httpHealthProbe{}).Run(context.Background(), cfg, group, *findUpstream(group, "primary"), ProbeConfig{Type: "http", Timeout: Duration{2 * time.Second}})
				if !probe.OK {
					t.Fatalf("accepted CA probe failed: %+v", probe)
				}
				rec := httptest.NewRecorder()
				m.engine.Handler("test").ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
				if rec.Code != http.StatusOK || rec.Body.String() != "trusted" {
					t.Fatalf("accepted CA forwarding = %d %q", rec.Code, rec.Body.String())
				}
			}
			assertUnchanged := func(old *Config, raw []byte) {
				t.Helper()
				disk, err := os.ReadFile(m.path)
				if err != nil || !bytes.Equal(disk, raw) || m.cfg != old || m.engine.Config() != old {
					t.Fatalf("invalid candidate changed disk or live config: %v", err)
				}
				assertServing()
			}

			assertServing()
			old, raw := m.cfg, bytes.Clone(m.raw)
			if err := os.Rename(oldPath, newPath); err != nil {
				t.Fatal(err)
			}
			badPath := filepath.Join(t.TempDir(), "missing-ca.pem")
			rejected := adminRequest(a, http.MethodPut, path, fmt.Sprintf(`{"name":"primary","tls_ca_file":%q}`, badPath))
			expectCode(t, rejected, http.StatusBadRequest)
			if !strings.Contains(rejected.Body.String(), "tls_ca_file") {
				t.Fatalf("missing CA validation detail: %s", rejected.Body.String())
			}
			assertUnchanged(old, raw)

			expectCode(t, adminRequest(a, http.MethodPut, path, fmt.Sprintf(`{"name":"primary","tls_ca_file":%q}`, newPath)), http.StatusOK)
			if m.cfg == old || findUpstream(m.cfg.Group("test"), "primary").TLSCAFile != newPath {
				t.Fatal("updated CA path was not published")
			}
			if staged && (m.cfg.Log.Format != "text" || m.saved.Log.Format != "json") {
				t.Fatal("CA repair lost the staged log format")
			}
			assertServing()

			old, raw = m.cfg, bytes.Clone(m.raw)
			writeCAFixture(t, newPath, append([]byte(malformedCAPEM), caPEM...))
			if err := m.Reload(); err == nil || apiErrorStatus(err) != http.StatusBadRequest || !strings.Contains(err.Error(), "invalid PEM") {
				t.Fatalf("reload with malformed CA = %v", err)
			}
			assertUnchanged(old, raw)
		})
	}
}
