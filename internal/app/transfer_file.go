package app

import (
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

const (
	transferFormat          = "linkgate-transfer"
	transferVersion         = 2
	transferMaxBytes        = 1 << 20
	transferMaxServices     = 64
	transferMaxRoutes       = 64
	transferMaxTotal        = 512
	transferMaxStatuses     = 500
	transferMaxRequirements = 4 + 10*transferMaxRoutes
	transferMaxArray        = max(transferMaxTotal, transferMaxRequirements, transferMaxStatuses)
)

// This is a wire schema, not a serialization of Config. New runtime fields
// must not start appearing in transfer files merely by being added to Config.
type transferFile struct {
	Format   string            `json:"format"`
	Version  int               `json:"version"`
	Mode     string            `json:"mode"`
	Services []transferService `json:"services"`
}

type transferService struct {
	ID           string                 `json:"id"`
	Name         string                 `json:"name,omitempty"`
	Port         int                    `json:"port,omitempty"`
	PathMode     string                 `json:"path_mode,omitempty"`
	HTTP         *transferHTTP          `json:"http,omitempty"`
	Policy       *transferServicePolicy `json:"policy,omitempty"`
	Routes       []transferRoute        `json:"routes"`
	Requirements []transferRequirement  `json:"requirements"`
}

type transferHTTP struct {
	ConnectTimeout          Duration `json:"connect_timeout,omitzero"`
	TLSHandshakeTimeout     Duration `json:"tls_handshake_timeout,omitzero"`
	ResponseHeaderTimeout   Duration `json:"response_header_timeout,omitzero"`
	StreamIdleTimeout       Duration `json:"stream_idle_timeout,omitzero"`
	UploadIdleTimeout       Duration `json:"upload_idle_timeout,omitzero"`
	IdleConnTimeout         Duration `json:"idle_conn_timeout,omitzero"`
	ReconnectAfterIdle      Duration `json:"reconnect_after_idle,omitzero"`
	KeepAlive               Duration `json:"keep_alive,omitzero"`
	MaxIdleConnsPerHost     int      `json:"max_idle_conns_per_host,omitempty"`
	DisableCompression      *bool    `json:"disable_compression,omitempty"`
	ResponseHeaderWarnAfter Duration `json:"response_header_warn_after,omitzero"`
}

type transferRoute struct {
	ID                    string               `json:"id"`
	Name                  string               `json:"name,omitempty"`
	Origin                string               `json:"origin,omitempty"`
	Kind                  string               `json:"kind"`
	Enabled               *bool                `json:"enabled"`
	Priority              *int                 `json:"priority,omitempty"`
	KeepClientHost        bool                 `json:"keep_client_host"`
	ConnectTimeout        Duration             `json:"connect_timeout,omitzero"`
	ResponseHeaderTimeout Duration             `json:"response_header_timeout,omitzero"`
	MaxBodyBytes          int64                `json:"max_body_bytes,omitempty"`
	FailureStatuses       *failureStatuses     `json:"failure_statuses,omitempty"`
	Policy                *transferRoutePolicy `json:"policy,omitempty"`
	Probe                 transferProbe        `json:"probe"`
}

type transferProbe struct {
	Type                    string   `json:"type"`
	Method                  string   `json:"method,omitempty"`
	Timeout                 Duration `json:"timeout,omitzero"`
	TimeoutSource           string   `json:"timeout_source,omitempty"`
	TimeoutPolicy           string   `json:"timeout_policy,omitempty"`
	ExpectPolicy            string   `json:"expect_policy,omitempty"`
	ExpectStatus            int      `json:"expect_status,omitempty"`
	SuppressOnRecentSuccess *bool    `json:"suppress_on_recent_success,omitempty"`
}

type transferRequirement struct {
	Code     string `json:"code"`
	RouteID  string `json:"route_id,omitempty"`
	Blocking bool   `json:"blocking"` // true: manual recreation, not an input field
}

type transferExportRequest struct {
	Mode     string       `json:"mode"`
	Services []string     `json:"services"`
	All      bool         `json:"all"`
	Keep     transferKeep `json:"keep"`
}

type transferKeep struct {
	Names   bool `json:"names"`
	Ports   bool `json:"ports"`
	Origins bool `json:"origins"`
}

type transferChoice struct {
	ServiceID   string                `json:"service_id"`
	Action      string                `json:"action"`
	Name        *string               `json:"name,omitempty"`
	Port        *int                  `json:"port,omitempty"`
	StripPrefix string                `json:"strip_prefix,omitempty"`
	Routes      []transferRouteChoice `json:"routes,omitempty"`
}

type transferRouteChoice struct {
	RouteID   string  `json:"route_id"`
	Name      *string `json:"name,omitempty"`
	URL       *string `json:"url,omitempty"`
	ProbePath string  `json:"probe_path,omitempty"`
}

// Requirement codes are deliberately finite. No source value, label, or key
// is interpolated into a requirement or an error.
var transferRequirements = map[string]struct{ route, blocking bool }{
	"strip_prefix_required": {}, "headers_unsupported": {false, true}, "rules_unsupported": {false, true},
	"url_required": {true, false}, "probe_path_required": {true, false},
	"route_headers_unsupported": {true, true}, "custom_kind_unsupported": {true, true},
	"probe_method_unsupported": {true, true}, "trust_unsupported": {true, true},
	"tls_verification_unsupported": {true, true}, "host_override_unsupported": {true, true},
	"url_parts_unsupported":             {true, true},
	"custom_service_policy_unsupported": {false, true}, "custom_route_policy_unsupported": {true, true},
	"custom_probe_policy_unsupported": {true, true},
}

func (s *transferService) require(code, route string) {
	s.Requirements = append(s.Requirements, transferRequirement{code, route, transferRequirements[code].blocking})
}

func transferError(status int, code string) *APIError { return &APIError{status, code} }

func makeTransferFile(cfg *Config, req transferExportRequest) (transferFile, error) {
	if req.Mode == "" {
		req.Mode = "template"
	}
	if req.Mode != "personal" && (req.Mode != "template" || req.Keep != (transferKeep{})) {
		return transferFile{}, transferError(400, "invalid_export_mode")
	}
	if req.All == (req.Services != nil) || !req.All && len(req.Services) == 0 {
		return transferFile{}, transferError(400, "invalid_export_selection")
	}
	if len(req.Services) > transferMaxServices {
		return transferFile{}, transferError(413, "transfer_limit")
	}
	selected := make(map[string]bool, len(req.Services))
	for _, name := range req.Services {
		if selected[name] || cfg.Group(name) == nil {
			return transferFile{}, transferError(400, "invalid_export_selection")
		}
		selected[name] = true
	}
	groups := make([]*GroupConfig, 0)
	for i := range cfg.Groups {
		if req.All || selected[cfg.Groups[i].Name] {
			groups = append(groups, &cfg.Groups[i])
		}
	}
	if cfg.UI.SortMode == "manual" {
		rank := make(map[string]int, len(cfg.UI.ServiceOrder))
		for i, name := range cfg.UI.ServiceOrder {
			rank[name] = i + 1
		}
		sort.SliceStable(groups, func(i, j int) bool {
			a, b := rank[groups[i].Name], rank[groups[j].Name]
			return a != 0 && (b == 0 || a < b)
		})
	}
	f := transferFile{transferFormat, transferVersion, req.Mode, make([]transferService, 0, len(groups))}
	if len(groups) > transferMaxServices {
		return transferFile{}, transferError(413, "transfer_limit")
	}
	total := 0
	for _, g := range groups {
		total += len(g.Upstreams)
		if len(g.Upstreams) > transferMaxRoutes || total > transferMaxTotal {
			return transferFile{}, transferError(413, "transfer_limit")
		}
		s := transferService{
			ID: fmt.Sprintf("service-%d", len(f.Services)+1), PathMode: g.PathMode,
			Routes: make([]transferRoute, 0, len(g.Upstreams)), Requirements: []transferRequirement{},
		}
		if req.Keep.Names {
			if !validTransferName(g.Name) {
				return transferFile{}, transferError(400, "unsupported_retained_name")
			}
			s.Name = g.Name
		}
		if req.Keep.Ports {
			_, p, _ := net.SplitHostPort(g.Listen)
			s.Port, _ = strconv.Atoi(p)
		}
		if req.Mode == "template" {
			projectTemplateService(&s, g.TimeoutOverrides)
		} else if o := transferHTTP(g.TimeoutOverrides); o != (transferHTTP{}) {
			s.HTTP = &o
		}
		if g.StripPrefix != "" {
			s.require("strip_prefix_required", "")
		}
		if len(g.AddHeaders) != 0 {
			s.require("headers_unsupported", "")
		}
		if len(g.UARules) != 0 {
			s.require("rules_unsupported", "")
		}
		ordered := g.Upstreams
		if req.Mode == "template" {
			ordered = append([]UpstreamConfig(nil), ordered...)
			stableSortByPriority(ordered)
		}
		for i, u := range ordered {
			if req.Keep.Names && !validTransferName(u.Name) {
				return transferFile{}, transferError(400, "unsupported_retained_name")
			}
			if req.Mode == "personal" && len(u.FailureStatuses) > transferMaxStatuses {
				return transferFile{}, transferError(413, "transfer_limit")
			}
			route := projectTransferRoute(cfg, u, req.Keep, &s, i)
			if req.Mode == "template" {
				projectTemplateRoute(&s, &route)
			}
			s.Routes = append(s.Routes, route)
		}
		f.Services = append(f.Services, s)
	}
	return f, nil
}

func projectTransferRoute(cfg *Config, u UpstreamConfig, keep transferKeep, s *transferService, index int) transferRoute {
	priority := u.PriorityValue()
	r := transferRoute{
		ID: fmt.Sprintf("line-%d", index+1), Enabled: boolPtr(u.IsEnabled()), Priority: &priority,
		KeepClientHost: u.KeepClientHost, ConnectTimeout: u.ConnectTimeout,
		ResponseHeaderTimeout: u.ResponseHeaderTimeout, MaxBodyBytes: u.MaxBodyBytes,
	}
	require := func(code string) { s.require(code, r.ID) }
	if keep.Names {
		r.Name = u.Name
	}
	switch k := strings.ToLower(strings.TrimSpace(u.Kind)); k {
	case "":
		r.Kind = "direct"
	case "direct", "ts", "zt", "frp", "cf":
		r.Kind = k
	default:
		r.Kind = "direct"
		require("custom_kind_unsupported")
	}
	if u.FailureStatuses != nil {
		r.FailureStatuses = &u.FailureStatuses
	}
	p, policy := effectiveProbe(cfg, u)
	r.Probe = transferProbe{Type: p.Type, Timeout: p.Timeout, TimeoutSource: policy.ProbeTimeoutSource,
		SuppressOnRecentSuccess: boolPtr(cfg.Health.SuppressOnRecentSuccess)}
	if u.Probe.SuppressOnRecentSuccess != nil {
		r.Probe.SuppressOnRecentSuccess = u.Probe.SuppressOnRecentSuccess
	}
	if p.Type == "http" {
		r.Probe.ExpectStatus = p.ExpectStatus
		switch p.Method {
		case "GET", "HEAD":
			r.Probe.Method = p.Method
		default:
			r.Probe.Method = "GET"
			require("probe_method_unsupported")
		}
		if p.Path != "" && p.Path != "/health" {
			require("probe_path_required")
		}
	}
	base, ok := parseTransferURL(strings.TrimSpace(u.URL))
	if !ok {
		require("url_parts_unsupported")
	} else {
		origin := (&url.URL{Scheme: base.Scheme, Host: base.Host}).String()
		if keep.Origins {
			r.Origin = origin
		}
		if !keep.Origins || base.EscapedPath() != "" && base.EscapedPath() != "/" {
			require("url_required")
		}
	}
	if len(u.Headers) != 0 {
		require("route_headers_unsupported")
	}
	if u.TLSCAFile != "" {
		require("trust_unsupported")
	}
	if u.TLSInsecureSkipVerify {
		require("tls_verification_unsupported")
	}
	if u.Host != "" || u.TLSServerName != "" {
		require("host_override_unsupported")
	}
	return r
}

func validTransferName(s string) bool { return len(s) <= 256 && validResourceName(s) == nil }
func validTransferPort(p int) bool    { return p > 0 && p <= 65535 }

func parseTransferURL(s string) (*url.URL, bool) {
	if s == "" || len(s) > 4096 || strings.TrimSpace(s) != s || strings.ContainsAny(s, "?#\\") {
		return nil, false
	}
	u, err := (UpstreamConfig{URL: s}).Base()
	if err != nil || u.User != nil || strings.Contains(u.Host, "%") || strings.HasSuffix(u.Host, ":") {
		return nil, false
	}
	return u, true
}

func validTransferPath(s string) bool {
	if len(s) > 4096 || strings.ContainsAny(s, "?#\\") {
		return false
	}
	_, err := parseEscapedPath(s)
	return err == nil
}

func validateTransferFile(f transferFile) error {
	if f.Format != transferFormat {
		return transferError(400, "invalid_transfer_format")
	}
	if f.Version != transferVersion {
		return transferError(400, "unsupported_transfer_version")
	}
	bad := transferError(400, "invalid_transfer_file")
	if f.Mode != "template" && f.Mode != "personal" || f.Services == nil {
		return bad
	}
	if len(f.Services) > transferMaxServices {
		return transferError(413, "transfer_limit")
	}
	total := 0
	for i, s := range f.Services {
		if s.ID != fmt.Sprintf("service-%d", i+1) || s.Routes == nil || s.Requirements == nil ||
			s.Name != "" && (!validTransferName(s.Name) || f.Mode != "personal") ||
			s.Port != 0 && (!validTransferPort(s.Port) || f.Mode != "personal") ||
			(s.PathMode != "" && s.PathMode != "legacy" && s.PathMode != pathModeSegments) ||
			s.HTTP != nil && (f.Mode != "personal" || validateHTTP(HTTPConfig(*s.HTTP)) != nil) ||
			s.Policy != nil && (f.Mode != "template" || !s.Policy.valid()) {
			return bad
		}
		total += len(s.Routes)
		if len(s.Routes) > transferMaxRoutes || total > transferMaxTotal || len(s.Requirements) > 4+10*len(s.Routes) {
			return transferError(413, "transfer_limit")
		}
		routeIDs := make(map[string]bool, len(s.Routes))
		for j, r := range s.Routes {
			if r.ID != fmt.Sprintf("line-%d", j+1) || r.Enabled == nil || r.MaxBodyBytes < 0 ||
				r.Name != "" && (!validTransferName(r.Name) || f.Mode != "personal") || !validTransferProbe(r.Probe, r.Kind, f.Mode) {
				return bad
			}
			if f.Mode == "template" {
				if r.Priority != nil || r.ConnectTimeout != (Duration{}) || r.ResponseHeaderTimeout != (Duration{}) || r.MaxBodyBytes != 0 ||
					r.FailureStatuses != nil || r.Policy == nil || !r.Policy.valid() {
					return bad
				}
			} else if r.Priority == nil || r.Policy != nil {
				return bad
			}
			switch r.Kind {
			case "direct", "ts", "zt", "frp", "cf":
			default:
				return bad
			}
			if r.Origin != "" {
				u, ok := parseTransferURL(r.Origin)
				if f.Mode != "personal" || !ok || u.Path != "" || u.String() != r.Origin {
					return bad
				}
			}
			if r.FailureStatuses != nil {
				if len(*r.FailureStatuses) > transferMaxStatuses {
					return transferError(413, "transfer_limit")
				}
				for _, code := range *r.FailureStatuses {
					if code < 100 || code > 599 {
						return bad
					}
				}
			}
			routeIDs[r.ID] = true
		}
		seen := make(map[transferRequirement]bool, len(s.Requirements))
		for _, req := range s.Requirements {
			spec, ok := transferRequirements[req.Code]
			if !ok || req.Blocking != spec.blocking || seen[req] || spec.route && !routeIDs[req.RouteID] || !spec.route && req.RouteID != "" {
				return bad
			}
			seen[req] = true
		}
	}
	return nil
}

func validTransferProbe(p transferProbe, kind, mode string) bool {
	if p.ExpectStatus != 0 && (p.ExpectStatus < 100 || p.ExpectStatus > 599) {
		return false
	}
	switch p.Type {
	case "http":
		if p.Method != "GET" && p.Method != "HEAD" {
			return false
		}
	case "tcp_connect":
		if p.Method != "" || p.ExpectStatus != 0 {
			return false
		}
	default:
		return false
	}
	if mode == "template" {
		return p.Timeout == (Duration{}) && p.TimeoutSource == "" && p.ExpectStatus == 0 && p.validTemplatePolicy()
	}
	if p.Timeout.Duration <= 0 || p.TimeoutPolicy != "" || p.ExpectPolicy != "" {
		return false
	}
	switch p.TimeoutSource {
	case "line_explicit", "global":
		return true
	case "channel_default":
		return p.Timeout == transferChannelProbe(p.Type, kind)
	default:
		return false
	}
}
