package app

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTLSVerificationReasonsMatchProbeAndForwarding(t *testing.T) {
	root, rootKey, rootPEM := makeTestCA(t)
	caPath := filepath.Join(t.TempDir(), "root.pem")
	writeCAFixture(t, caPath, rootPEM)
	now := time.Now()
	intermediate := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "synthetic-intermediate"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign,
	}
	intermediate, intermediateKey := signTestCertificate(t, intermediate, root, rootKey)
	const correctName = "synthetic-route.test"
	const wrongName = "synthetic-other.test"
	for _, tc := range []struct {
		name       string
		serverName string
		notBefore  time.Time
		notAfter   time.Time
		parent     *x509.Certificate
		signer     crypto.Signer
		selfIssued bool
		withChain  bool
		want       CertificateErrorReason
	}{
		{name: "hostname mismatch", serverName: wrongName, parent: root, signer: rootKey, want: CertificateReasonHostnameMismatch},
		{name: "expired", notBefore: now.Add(-2 * time.Hour), notAfter: now.Add(-time.Hour), parent: root, signer: rootKey, want: CertificateReasonExpired},
		{name: "not yet valid", notBefore: now.Add(time.Hour), notAfter: now.Add(2 * time.Hour), parent: root, signer: rootKey, want: CertificateReasonNotYetValid},
		{name: "missing intermediate", parent: intermediate, signer: intermediateKey, want: CertificateReasonUnknownAuthority},
		{name: "self-issued but not self-signed", parent: intermediate, signer: intermediateKey, selfIssued: true, want: CertificateReasonUnknownAuthority},
		{name: "valid complete chain", parent: intermediate, signer: intermediateKey, withChain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := &x509.Certificate{
				SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: correctName}, DNSNames: []string{correctName},
				NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
				KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}
			if !tc.notBefore.IsZero() {
				leaf.NotBefore, leaf.NotAfter = tc.notBefore, tc.notAfter
			}
			if tc.selfIssued {
				leaf.Subject = tc.parent.Subject
			}
			leaf, key := signTestCertificate(t, leaf, tc.parent, tc.signer)
			if tc.selfIssued && (!bytes.Equal(leaf.RawSubject, leaf.RawIssuer) || leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) == nil) {
				t.Fatal("fixture must be self-issued but not self-signed")
			}
			cert := tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}
			if tc.withChain {
				cert.Certificate = append(cert.Certificate, tc.parent.Raw)
			}
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			}))
			server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			server.StartTLS()
			defer server.Close()

			serverName := tc.serverName
			if serverName == "" {
				serverName = correctName
			}
			cfg := testConfig(UpstreamConfig{Name: "route", URL: server.URL, TLSServerName: serverName, TLSCAFile: caPath})
			engine, store, _ := testEngine(t, cfg)
			group := cfg.Group("test")
			probe := (httpHealthProbe{}).Run(context.Background(), cfg, group, group.Upstreams[0], ProbeConfig{Type: "http", Timeout: Duration{2 * time.Second}})
			response := httptest.NewRecorder()
			engine.Handler("test").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))
			state := testState(t, store, cfg, "route")

			wantConnected, wantStatus := tc.want == "", http.StatusBadGateway
			if wantConnected {
				wantStatus = http.StatusNoContent
			}
			if probe.OK != wantConnected || probe.Reach != wantConnected || probe.Reason != string(tc.want) || state.LastRequestReason != probe.Reason || response.Code != wantStatus {
				t.Fatalf("probe=%+v forward_status=%d forward_reason=%q; want connected=%t status=%d reason=%q", probe, response.Code, state.LastRequestReason, wantConnected, wantStatus, tc.want)
			}
			for _, text := range []string{probe.Error, state.LastRequestError, response.Body.String()} {
				if strings.Contains(text, correctName) || strings.Contains(text, wrongName) || strings.Contains(text, intermediate.Subject.CommonName) {
					t.Fatalf("TLS error leaked a certificate identity: %s", text)
				}
			}
		})
	}
}

// signTestCertificate uses the new key itself as signer when signer is nil.
func signTestCertificate(t *testing.T, template, parent *x509.Certificate, signer crypto.Signer) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if signer == nil {
		signer = key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}
