package app

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHTTPProbeDeadlineAttribution(t *testing.T) {
	stallHeaders := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer stallHeaders.Close()

	// TCP connects, but nothing consumes the client hello or responds to it.
	stallTLS, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stallTLS.Close()

	for _, phase := range []struct {
		name     string
		url      string
		stageErr string
	}{
		{"response_headers", stallHeaders.URL, "timeout awaiting response headers"},
		{"tls_handshake", "https://" + stallTLS.Addr().String(), "TLS handshake timeout"},
	} {
		t.Run(phase.name, func(t *testing.T) {
			for _, tc := range []struct {
				name   string
				budget time.Duration
				stage  time.Duration
				error  string
			}{
				{"total_shorter", 30 * time.Millisecond, 250 * time.Millisecond, "probe total budget 30ms exhausted"},
				{"equal", 30 * time.Millisecond, 30 * time.Millisecond, "probe total budget 30ms exhausted"},
				{"stage_shorter", 250 * time.Millisecond, 15 * time.Millisecond, phase.stageErr},
			} {
				t.Run(tc.name, func(t *testing.T) {
					cfg := testConfig(UpstreamConfig{Name: "route", URL: phase.url})
					cfg.HTTP.ResponseHeaderTimeout = Duration{tc.stage}
					cfg.HTTP.TLSHandshakeTimeout = Duration{tc.stage}
					g := &cfg.Groups[0]
					result := (httpHealthProbe{}).Run(t.Context(), cfg, g, g.Upstreams[0], ProbeConfig{Timeout: Duration{tc.budget}})
					if result.OK || result.Reach || result.Class != "unreachable" || !strings.Contains(result.Error, tc.error) {
						t.Fatalf("probe = %+v, want %q", result, tc.error)
					}
				})
			}
		})
	}
}
