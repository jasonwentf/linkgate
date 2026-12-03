package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestManualProbeFailureObservationsExcludeEndpointIdentity(t *testing.T) {
	// An overlong DNS label is rejected by the Go resolver without a query.
	t.Setenv("GODEBUG", "netdns=go")
	queryName := strings.Repeat("q", 64) + ".invalid"

	ca, caKey, caPEM := makeTestCA(t)
	leaf, leafKey := makeTestLeaf(t, ca, caKey)
	cert, err := tls.X509KeyPair(leaf, leafKey)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	defer server.Close()
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name       string
		u          UpstreamConfig
		wantError  string
		wantReason string
		identities []string
	}{
		{"http_dns", UpstreamConfig{URL: "http://" + queryName}, "DNS lookup failed: no such host", "", []string{queryName}},
		{"tcp_dns", UpstreamConfig{URL: "http://" + queryName, Probe: ProbeConfig{Type: "tcp_connect"}}, "DNS lookup failed: no such host", "", []string{queryName}},
		{"tls_san", UpstreamConfig{URL: server.URL, TLSServerName: "expected-name.invalid", TLSCAFile: caFile},
			certificateErrorSummary(string(CertificateReasonHostnameMismatch)), string(CertificateReasonHostnameMismatch), []string{"route.test", "expected-name.invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.u.Name = "primary"
			cfg := testConfig(tc.u)
			cfg.DataDir = t.TempDir()
			engine, store, events := testEngine(t, cfg)
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			monitor := NewHealthMonitor(cfg, store, events, logger)
			admin := NewAdminServer(cfg, engine, store, events, "", logger)
			admin.SetProber(monitor)

			w := adminRequest(admin, http.MethodPost, "/__linkgate/v1/probe?group=test&upstream=primary", "")
			expectCode(t, w, http.StatusOK)
			var result ProbeResult
			if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.Reach || result.Error != tc.wantError || result.Reason != tc.wantReason {
				t.Fatalf("manual probe = %+v, want error %q and reason %q", result, tc.wantError, tc.wantReason)
			}
			state := testState(t, store, cfg, "primary")
			if state.LastProbeError != tc.wantError || state.LastProbeReason != tc.wantReason {
				t.Fatalf("unexpected probe observation: %q (%q)", state.LastProbeError, state.LastProbeReason)
			}
			probeEvents, _ := events.QueryStream("test", "state", "probe", 0, 100)
			if len(probeEvents) != 1 || !strings.Contains(probeEvents[0].Message, tc.wantError) || !strings.Contains(logs.String(), tc.wantError) {
				t.Fatalf("missing diagnostic: logs %s; events %+v", logs.String(), probeEvents)
			}
			for _, output := range []string{w.Body.String(), state.LastProbeError, probeEvents[0].Message, logs.String()} {
				for _, identity := range tc.identities {
					if strings.Contains(output, identity) {
						t.Errorf("probe observation contains synthetic endpoint identity %q: %s", identity, output)
					}
				}
			}
		})
	}
}

func TestProbeFailureDedupUsesNetworkCategory(t *testing.T) {
	cfg := testConfig()
	var logs bytes.Buffer
	monitor := NewHealthMonitor(cfg, nil, nil, slog.New(slog.NewJSONHandler(&logs, nil)))
	for _, tc := range []struct {
		name, server string
		timeout      bool
	}{
		{"synthetic-query-a.invalid", "192.0.2.53:53", false},
		{"synthetic-query-b.invalid", "[2001:db8::53]:53", false},
		{"synthetic-query-a.invalid", "192.0.2.53:53", true},
	} {
		err := &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{
			Name: tc.name, Server: tc.server, Err: "synthetic resolver details", IsTimeout: tc.timeout,
		}}
		monitor.logProbeResult(t.Context(), "test", "route", unreachableProbeError(0, err), false)
	}
	type record struct {
		Level string
		Error string
		Count int `json:"consecutive_failures"`
	}
	var records []record
	dec := json.NewDecoder(bytes.NewReader(logs.Bytes()))
	for dec.More() {
		var r record
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		records = append(records, r)
	}
	if len(records) != 2 || records[0].Level != "WARN" || records[0].Error != "DNS lookup failed" || records[0].Count != 1 ||
		records[1].Level != "WARN" || records[1].Error != "DNS lookup failed: i/o timeout" || records[1].Count != 3 {
		t.Fatalf("unexpected WARN records: %+v", records)
	}
}

func TestForwardFailureObservationsExcludeNetworkAddresses(t *testing.T) {
	cfg := testConfig(
		UpstreamConfig{Name: "primary", URL: "http://primary.invalid", Priority: intPtr(1)},
		UpstreamConfig{Name: "backup", URL: "http://backup.invalid", Priority: intPtr(2)},
	)
	cfg.Retry.MaxAttempts = 2
	engine, store, events := testEngine(t, cfg)
	var logs bytes.Buffer
	engine.log = slog.New(slog.NewJSONHandler(&logs, nil))
	const (
		queryName = "synthetic-private-query.invalid"
		resolver  = "192.0.2.53:53"
		address   = "192.0.2.1:4242"
	)
	errByRoute := map[string]error{
		"primary": &net.DNSError{Name: queryName, Server: resolver, Err: "no such host", IsNotFound: true},
		"backup":  os.NewSyscallError("connect", syscall.ECONNREFUSED),
	}
	for _, u := range engine.groups["test"].upstreams {
		err := fmt.Errorf("synthetic wrapper %s: %w", address, &net.OpError{
			Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 4242}, Err: errByRoute[u.cfg.Name],
		})
		u.transport.DialContext = func(context.Context, string, string) (net.Conn, error) { return nil, err }
	}
	w := httptest.NewRecorder()
	engine.Handler("test").ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	expectCode(t, w, http.StatusBadGateway)
	primary := testState(t, store, cfg, "primary")
	backup := testState(t, store, cfg, "backup")
	if !strings.Contains(primary.LastRequestError, "DNS lookup failed: no such host") || !strings.Contains(backup.LastRequestError, "connection refused") {
		t.Fatalf("unexpected request diagnostics: primary=%q backup=%q", primary.LastRequestError, backup.LastRequestError)
	}
	failover, _ := events.QueryStream("test", "state", "failover", 0, 100)
	failed, _ := events.QueryStream("test", "request", "request", 0, 100)
	if len(failover) != 1 || !strings.Contains(failover[0].Message, "DNS lookup failed: no such host") ||
		len(failed) == 0 || !strings.Contains(failed[0].Message, "connection refused") || !strings.Contains(logs.String(), "DNS lookup failed: no such host") {
		t.Fatalf("missing diagnostic: logs %s; events %+v / %+v", logs.String(), failover, failed)
	}
	for _, output := range []string{w.Body.String(), logs.String(), primary.LastRequestError, backup.LastRequestError, failover[0].Message, failed[0].Message} {
		for _, identity := range []string{queryName, resolver, address} {
			if strings.Contains(output, identity) {
				t.Errorf("forwarding observation contains synthetic endpoint identity %q: %s", identity, output)
			}
		}
	}
}
