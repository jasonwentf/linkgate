package app

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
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
	template := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: ca.Subject,
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
	}
	selfIssued, _ := signTestCertificate(t, template, ca, caKey)
	wrongIssuer := *template
	wrongIssuer.Subject = pkix.Name{CommonName: "synthetic-other-issuer"}
	wrongIssuerLeaf, _ := signTestCertificate(t, template, &wrongIssuer, nil)
	template.BasicConstraintsValid, template.IsCA = true, true
	template.KeyUsage = x509.KeyUsageDigitalSignature
	badCA, _ := signTestCertificate(t, template, template, nil)
	dir := t.TempDir()
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"invalid base64 before valid CA", append([]byte(malformedCAPEM), caPEM...), "invalid PEM"},
		{"unclosed block before valid CA", append([]byte("-----BEGIN CERTIFICATE-----\nAAAA\n"), caPEM...), "invalid PEM"},
		{"invalid DER before valid CA", append([]byte("-----BEGIN CERTIFICATE-----\nAA==\n-----END CERTIFICATE-----\n"), caPEM...), "invalid certificate"},
		{"non CA before valid CA", bytes.Join([][]byte{leaf, caPEM}, nil), "non-CA and non-self-signed certificate"},
		{"self-issued but signed by another key", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: selfIssued.Raw}), "non-CA and non-self-signed certificate"},
		{"own signature but different issuer", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: wrongIssuerLeaf.Raw}), "non-CA and non-self-signed certificate"},
		{"self-signed CA without signing usage", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: badCA.Raw}), "certificate-signing key usage"},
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

func TestTLSCABundleTrustsSelfSignedLeaf(t *testing.T) {
	ca, caKey, caPEM := makeTestCA(t)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "synthetic-route.test"},
		DNSNames:  []string{"synthetic-route.test"},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
	}
	leaf, key := signTestCertificate(t, template, template, nil)
	caSignedLeaf, _ := signTestCertificate(t, template, ca, caKey)
	leafPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}}}
	server.StartTLS()
	t.Cleanup(server.Close)

	for _, tc := range []struct {
		name   string
		bundle []byte
		wantCA bool
	}{
		{name: "no bundle"},
		{name: "self-signed leaf only", bundle: leafPEM},
		{name: "CA and self-signed leaf", bundle: bytes.Join([][]byte{caPEM, leafPEM}, nil), wantCA: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var path string
			if tc.bundle != nil {
				path = filepath.Join(t.TempDir(), "route.pem")
				writeCAFixture(t, path, tc.bundle)
			}
			cfg := testConfig(UpstreamConfig{Name: "route", URL: server.URL, TLSServerName: leaf.DNSNames[0], TLSCAFile: path})
			engine, _, _ := testEngine(t, cfg)
			group := cfg.Group("test")
			u := group.Upstreams[0]
			if path != "" {
				_, err := caSignedLeaf.Verify(x509.VerifyOptions{Roots: u.tlsRootCAs, DNSName: leaf.DNSNames[0]})
				if (err == nil) != tc.wantCA {
					t.Fatalf("CA-signed certificate verification = %v; want trusted=%t", err, tc.wantCA)
				}
			}
			probe := (httpHealthProbe{}).Run(context.Background(), cfg, group, u, ProbeConfig{Type: "http", Timeout: Duration{2 * time.Second}})
			response := httptest.NewRecorder()
			engine.Handler("test").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))
			if path == "" {
				if probe.OK || probe.Reach || probe.Reason != string(CertificateReasonSelfSignedLeaf) || response.Code != http.StatusBadGateway {
					t.Fatalf("unconfigured leaf was not rejected: probe=%+v forward status=%d", probe, response.Code)
				}
			} else if !probe.OK || !probe.Reach || probe.HTTPStatus != http.StatusNoContent || response.Code != http.StatusNoContent {
				t.Fatalf("pinned leaf did not connect: probe=%+v forward status=%d", probe, response.Code)
			}
		})
	}
}

func TestBareSelfSignedTLSLeafDoesNotAuthorizeDescendants(t *testing.T) {
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "synthetic-bare-leaf"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
	}
	leaf, key := signTestCertificate(t, template, template, nil)

	// CreateCertificate always emits v3. Drop the explicit version and re-sign
	// to exercise v1, which Go can otherwise use to verify child signatures.
	var envelope struct {
		TBS       asn1.RawValue
		Algorithm pkix.AlgorithmIdentifier
		Signature asn1.BitString
	}
	if _, err := asn1.Unmarshal(leaf.Raw, &envelope); err != nil {
		t.Fatal(err)
	}
	var version asn1.RawValue
	tbsFields, err := asn1.Unmarshal(envelope.TBS.Bytes, &version)
	if err != nil {
		t.Fatal(err)
	}
	envelope.TBS = asn1.RawValue{Tag: asn1.TagSequence, IsCompound: true, Bytes: tbsFields}
	tbs, err := asn1.Marshal(envelope.TBS)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(tbs)
	signature, err := key.Sign(rand.Reader, digest[:], crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	envelope.Signature = asn1.BitString{Bytes: signature, BitLength: len(signature) * 8}
	der, err := asn1.Marshal(envelope)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	if leaf.Version != 1 || leaf.IsCA || len(leaf.Extensions) != 0 {
		t.Fatal("fixture must be an extension-free v1 leaf")
	}
	childTemplate := *template
	childTemplate.SerialNumber = big.NewInt(2)
	childTemplate.Subject = pkix.Name{CommonName: "synthetic-child"}
	child, _ := signTestCertificate(t, &childTemplate, leaf, key)
	unconstrained := x509.NewCertPool()
	unconstrained.AddCert(leaf)
	if _, err := child.Verify(x509.VerifyOptions{Roots: unconstrained}); err != nil {
		t.Fatalf("fixture must chain to the v1 certificate in an unconstrained pool: %v", err)
	}

	path := filepath.Join(t.TempDir(), "bare-leaf.pem")
	writeCAFixture(t, path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw}))
	roots, _, err := loadTLSRoots(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots}); err != nil {
		t.Fatalf("pinned v1 leaf failed verification: %v", err)
	}
	if _, err := child.Verify(x509.VerifyOptions{Roots: roots}); err == nil {
		t.Fatal("pinned v1 leaf authorized a child certificate")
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
