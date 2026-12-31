package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEffectiveLinePolicyDefaultsAndPriority(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "route", URL: "http://upstream.invalid"})
	base := cfg.Groups[0].Upstreams[0]
	for _, tc := range []struct {
		name       string
		u          UpstreamConfig
		probe      ProbeConfig
		legacy     time.Duration
		wantTO     time.Duration
		wantTOFrom string
		wantCodes  []int
		wantFrom   string
	}{
		{name: "ordinary default", u: base, wantTO: 3 * time.Second, wantTOFrom: "channel_default", wantCodes: []int{}, wantFrom: "channel_default"},
		{name: "cf default", u: withKind(base, "cf"), wantTO: 8 * time.Second, wantTOFrom: "channel_default", wantCodes: []int{524}, wantFrom: "channel_default"},
		{name: "tcp cf does not widen", u: withKindAndProbe(base, "cf", "tcp_connect"), wantTO: 3 * time.Second, wantTOFrom: "channel_default", wantCodes: []int{524}, wantFrom: "channel_default"},
		{name: "legacy global", u: withKind(base, "cf"), legacy: 250 * time.Millisecond, wantTO: 250 * time.Millisecond, wantTOFrom: "global", wantCodes: []int{524}, wantFrom: "channel_default"},
		{name: "new global", u: withKind(base, "cf"), probe: ProbeConfig{Timeout: Duration{180 * time.Millisecond}}, wantTO: 180 * time.Millisecond, wantTOFrom: "global", wantCodes: []int{524}, wantFrom: "channel_default"},
		{name: "line wins", u: withKindAndTimeout(base, "cf", 70*time.Millisecond), probe: ProbeConfig{Timeout: Duration{180 * time.Millisecond}}, wantTO: 70 * time.Millisecond, wantTOFrom: "line_explicit", wantCodes: []int{524}, wantFrom: "channel_default"},
		{name: "explicit empty disables", u: withKindAndStatuses(base, "cf", []int{}), wantTO: 8 * time.Second, wantTOFrom: "channel_default", wantCodes: []int{}, wantFrom: "line_explicit"},
		{name: "explicit replacement", u: withKindAndStatuses(base, "cf", []int{503}), wantTO: 8 * time.Second, wantTOFrom: "channel_default", wantCodes: []int{503}, wantFrom: "line_explicit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg.Health.Timeout = Duration{tc.legacy}
			cfg.Health.Probe = tc.probe
			got := resolveLinePolicy(cfg, tc.u)
			if got.ProbeTimeout.Duration != tc.wantTO || got.ProbeTimeoutSource != tc.wantTOFrom {
				t.Fatalf("timeout policy = %+v, want %s/%s", got.ProbeTimeout, tc.wantTO, tc.wantTOFrom)
			}
			if !equalInts(got.FailureStatuses, tc.wantCodes) || got.FailureStatusesSource != tc.wantFrom {
				t.Fatalf("failure policy = %+v/%s, want %v/%s", got.FailureStatuses, got.FailureStatusesSource, tc.wantCodes, tc.wantFrom)
			}
		})
	}
}

func TestFailureStatusesPreserveNilEmptyAndValuesAcrossFormats(t *testing.T) {
	for _, want := range [][]int{nil, {}, {503, 524}} {
		t.Run(statusesName(want), func(t *testing.T) {
			cfg := testConfig(UpstreamConfig{Name: "route", URL: "http://upstream.invalid", FailureStatuses: want})
			raw, err := cfg.Marshal()
			if err != nil {
				t.Fatal(err)
			}
			got, err := Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			assertStatuses(t, got.Groups[0].Upstreams[0].FailureStatuses, want)

			jsonRaw, err := json.Marshal(cfg.Groups[0].Upstreams[0])
			if err != nil {
				t.Fatal(err)
			}
			var roundtrip UpstreamConfig
			if err := json.Unmarshal(jsonRaw, &roundtrip); err != nil {
				t.Fatal(err)
			}
			assertStatuses(t, roundtrip.FailureStatuses, want)
		})
	}
}

func TestUpstreamJSONRejectsUnknownFields(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"priorty":0}`, "priorty"},
		{`{"probe":{"typo":"http"}}`, "probe.typo"},
		{`{"Failure_Statuses":[]}`, "Failure_Statuses"},
	} {
		var u UpstreamConfig
		if err := json.Unmarshal([]byte(tc.input), &u); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Unmarshal(%s) = %v, want %q", tc.input, err, tc.want)
		}
	}
	var u UpstreamConfig
	if err := json.Unmarshal([]byte(`{"headers":{"X-Arbitrary":"value"},"probe":{"type":"http"}}`), &u); err != nil || u.Headers["X-Arbitrary"] != "value" {
		t.Fatalf("valid upstream with custom headers was not decoded: %v", err)
	}
}

func TestFailureStatusesStructuredCRUDUsesNullAsInheritance(t *testing.T) {
	m, a, cfg := managerFixture(t)
	u := findUpstream(cfg.Group("test"), "primary")
	if u == nil || u.FailureStatuses != nil {
		t.Fatalf("fixture must begin with inherited statuses: %+v", u)
	}
	path := "/__linkgate/v1/groups/test/upstreams"
	expectCode(t, adminRequest(a, http.MethodPut, path, `{"name":"primary","comment":"unrelated"}`), http.StatusOK)
	assertStatuses(t, findUpstream(m.cfg.Group("test"), "primary").FailureStatuses, nil)
	expectCode(t, adminRequest(a, http.MethodPut, path, `{"name":"primary","failure_statuses":[]}`), http.StatusOK)
	assertStatuses(t, findUpstream(m.cfg.Group("test"), "primary").FailureStatuses, []int{})
	expectCode(t, adminRequest(a, http.MethodPut, path, `{"name":"primary","failure_statuses":[503]}`), http.StatusOK)
	assertStatuses(t, findUpstream(m.cfg.Group("test"), "primary").FailureStatuses, []int{503})
	expectCode(t, adminRequest(a, http.MethodPut, path, `{"name":"primary","failure_statuses":null}`), http.StatusOK)
	assertStatuses(t, findUpstream(m.cfg.Group("test"), "primary").FailureStatuses, nil)
	loaded, err := Load(m.path)
	if err != nil {
		t.Fatal(err)
	}
	assertStatuses(t, loaded.Groups[0].Upstreams[0].FailureStatuses, nil)
}

func TestEffectivePolicyDoesNotResetCountersWhenKindOrStrategyChanges(t *testing.T) {
	cfg := testConfig(UpstreamConfig{Name: "route", URL: "http://upstream.invalid", Kind: "direct"})
	_, store, _ := testEngine(t, cfg)
	store.RecordFailure(cfg, "test", "route", "dial failed", 0)
	before := testState(t, store, cfg, "route")
	raw, err := cfg.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	next, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	next.Groups[0].Upstreams[0].Kind = "cf"
	next.Groups[0].Upstreams[0].Probe.Timeout = Duration{120 * time.Millisecond}
	next.Groups[0].Upstreams[0].FailureStatuses = []int{}
	store.Load(next, configThresholds(next), store)
	after := testState(t, store, next, "route")
	if after.RequestsFailed != before.RequestsFailed || after.LastRequestError != before.LastRequestError || after.ConsecutiveFailures != before.ConsecutiveFailures {
		t.Fatalf("kind/policy edit reset route counters: before=%+v after=%+v", before, after)
	}
}

func TestProbeBudgetUsesScaledChannelDefaultsAndTotalDeadline(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer slow.Close()
	cfg := testConfig(UpstreamConfig{Name: "route", URL: slow.URL})
	ordinary := cfg.Groups[0].Upstreams[0]
	cf := withKind(ordinary, "cf")
	defaults := probeChannelDefaults{http: 10 * time.Millisecond, cf: 50 * time.Millisecond, tcp: 10 * time.Millisecond}
	ordinaryPolicy := resolveLinePolicyWithDefaults(cfg, ordinary, defaults)
	cfPolicy := resolveLinePolicyWithDefaults(cfg, cf, defaults)
	ordinaryResult := (httpHealthProbe{}).Run(context.Background(), cfg, &cfg.Groups[0], ordinary, ProbeConfig{Type: "http", Path: "/health", Method: "GET", Timeout: ordinaryPolicy.ProbeTimeout})
	cfResult := (httpHealthProbe{}).Run(context.Background(), cfg, &cfg.Groups[0], cf, ProbeConfig{Type: "http", Path: "/health", Method: "GET", Timeout: cfPolicy.ProbeTimeout})
	if ordinaryResult.Reach || !cfResult.Reach || !cfResult.OK {
		t.Fatalf("scaled budget results ordinary=%+v cf=%+v", ordinaryResult, cfResult)
	}

	never := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer never.Close()
	cfg.Groups[0].Upstreams[0].URL = never.URL
	result := (httpHealthProbe{}).Run(context.Background(), cfg, &cfg.Groups[0], cfg.Groups[0].Upstreams[0], ProbeConfig{Type: "http", Timeout: Duration{20 * time.Millisecond}})
	if result.Reach || result.LatencyMS > 250 || result.Class != "unreachable" || !strings.Contains(result.Error, "probe total budget 20ms exhausted") {
		t.Fatalf("total deadline result = %+v", result)
	}
}

func TestTLSFailureReasonStableAndDoesNotLeakCertificateNames(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	cfg := testConfig(UpstreamConfig{Name: "route", URL: server.URL})
	// Allow for a cold system root store under -race. The adjacent deadline
	// test covers timing; this test must reach certificate verification.
	result := (httpHealthProbe{}).Run(context.Background(), cfg, &cfg.Groups[0], cfg.Groups[0].Upstreams[0], ProbeConfig{Type: "http", Timeout: Duration{5 * time.Second}})
	if result.Reach || result.Reason != string(CertificateReasonSelfSignedLeaf) {
		t.Fatalf("TLS probe result = %+v", result)
	}
	if strings.Contains(result.Error, "127.0.0.1") || strings.Contains(result.Error, "localhost") {
		t.Fatalf("TLS error leaked endpoint identity: %q", result.Error)
	}
	wrapped := &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}
	if got := certificateErrorReason(wrapped); got != string(CertificateReasonUnknownAuthority) {
		t.Fatalf("unknown authority reason = %q", got)
	}
	future := &x509.Certificate{NotBefore: time.Now().Add(time.Hour), NotAfter: time.Now().Add(2 * time.Hour)}
	if got := certificateErrorReason(x509.CertificateInvalidError{Cert: future, Reason: x509.Expired}); got != string(CertificateReasonNotYetValid) {
		t.Fatalf("not-yet-valid reason = %q", got)
	}
}

func TestTLSCAFileAppliesToProbeAndForwarding(t *testing.T) {
	caCert, caKey, caPEM := makeTestCA(t)
	leafCert, leafKey := makeTestLeaf(t, caCert, caKey)
	cert, err := tls.X509KeyPair(leafCert, leafKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "trusted")
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	caPath := filepath.Join(t.TempDir(), "route-ca.pem")
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(UpstreamConfig{Name: "route", URL: server.URL, TLSServerName: "route.test", TLSCAFile: caPath})
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	probe := (httpHealthProbe{}).Run(context.Background(), cfg, &cfg.Groups[0], cfg.Groups[0].Upstreams[0], ProbeConfig{Type: "http", Timeout: Duration{500 * time.Millisecond}})
	if !probe.OK || probe.Reason != "" {
		t.Fatalf("trusted CA probe = %+v", probe)
	}
	engine, _, _ := testEngine(t, cfg)
	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	response := httptest.NewRecorder()
	engine.Handler("test").ServeHTTP(response, request)
	if response.Code != http.StatusOK || response.Body.String() != "trusted" {
		t.Fatalf("trusted CA forwarding = %d %q", response.Code, response.Body.String())
	}

	bad := testConfig(UpstreamConfig{Name: "route", URL: server.URL, TLSCAFile: filepath.Join(t.TempDir(), "missing.pem")})
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "tls_ca_file") {
		t.Fatalf("missing CA validation error = %v", err)
	}
}

func TestCF524IsReturnedOnceAndDoesNotFailover(t *testing.T) {
	var backupHits atomic.Int32
	cf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(524)
		_, _ = io.WriteString(w, "edge timeout")
	}))
	defer cf.Close()
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backupHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer backup.Close()
	cfg := testConfig(
		UpstreamConfig{Name: "cf", Kind: "cf", URL: cf.URL, Priority: intPtr(10)},
		UpstreamConfig{Name: "backup", URL: backup.URL, Priority: intPtr(20)},
	)
	cfg.Retry.MaxAttempts = 2
	engine, store, _ := testEngine(t, cfg)
	response := httptest.NewRecorder()
	engine.Handler("test").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))
	if response.Code != 524 || backupHits.Load() != 0 {
		t.Fatalf("524 response=%d backup_hits=%d body=%q", response.Code, backupHits.Load(), response.Body.String())
	}
	if state := testState(t, store, cfg, "cf"); state.RequestsFailed != 1 || state.ConsecutiveFailures != 1 {
		t.Fatalf("524 state = %+v", state)
	}
}

func TestOrdinaryUnconfigured5xxDoesNotLowerRouteHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer server.Close()
	cfg := testConfig(UpstreamConfig{Name: "ordinary", URL: server.URL})
	engine, store, _ := testEngine(t, cfg)
	response := httptest.NewRecorder()
	engine.Handler("test").ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("ordinary 503 response=%d", response.Code)
	}
	state := testState(t, store, cfg, "ordinary")
	if state.Status == StatusUnhealthy || state.ConsecutiveFailures != 0 || state.RequestsFailed != 1 {
		t.Fatalf("ordinary 503 state = %+v", state)
	}
}

func withKind(u UpstreamConfig, kind string) UpstreamConfig { u.Kind = kind; return u }
func withKindAndProbe(u UpstreamConfig, kind, probeType string) UpstreamConfig {
	u.Kind, u.Probe.Type = kind, probeType
	return u
}
func withKindAndTimeout(u UpstreamConfig, kind string, timeout time.Duration) UpstreamConfig {
	u.Kind, u.Probe.Timeout = kind, Duration{timeout}
	return u
}
func withKindAndStatuses(u UpstreamConfig, kind string, statuses []int) UpstreamConfig {
	u.Kind, u.FailureStatuses = kind, statuses
	return u
}
func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func statusesName(v []int) string {
	if v == nil {
		return "nil"
	}
	if len(v) == 0 {
		return "empty"
	}
	return "values"
}
func assertStatuses(t *testing.T, got, want []int) {
	t.Helper()
	if (got == nil) != (want == nil) || !equalInts(got, want) {
		t.Fatalf("statuses=%v (nil=%v), want=%v (nil=%v)", got, got == nil, want, want == nil)
	}
}

func makeTestCA(t *testing.T) (*x509.Certificate, *rsa.PrivateKey, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Linkgate Test CA"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func makeTestLeaf(t *testing.T, ca *x509.Certificate, caKey *rsa.PrivateKey) ([]byte, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "route.test"}, DNSNames: []string{"route.test"}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}
