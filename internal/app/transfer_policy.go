package app

import "time"

// Template presets are deliberately finite. Do not bucket arbitrary source
// values: doing so would silently change behavior. Personal files use exact
// values instead; anonymous files block on settings outside this vocabulary.
type transferServicePolicy struct {
	Connect        string `json:"connect,omitempty"`
	ResponseHeader string `json:"response_header,omitempty"`
	StreamIdle     string `json:"stream_idle,omitempty"`
	Compression    string `json:"compression,omitempty"`
}

type transferRoutePolicy struct {
	Connect        string `json:"connect,omitempty"`
	ResponseHeader string `json:"response_header,omitempty"`
	Body           string `json:"body"`
	Failure        string `json:"failure"`
}

var (
	transferConnect = map[string]Duration{"standard": {2 * time.Second}}
	transferLong    = map[string]Duration{"standard": {600 * time.Second}, "extended": {900 * time.Second}}
	transferProbeTO = map[string]Duration{"standard": {3 * time.Second}, "cloudflare": {8 * time.Second}}
)

func transferDurationPreset(d Duration, presets map[string]Duration) string {
	if d.Duration == 0 {
		return ""
	}
	for name, value := range presets {
		if d == value {
			return name
		}
	}
	return "custom"
}

func validTransferPreset(name string, presets map[string]Duration) bool {
	return name == "" || presets[name].Duration != 0
}

func projectTemplateService(s *transferService, h HTTPConfig) {
	p := transferServicePolicy{
		Connect:        transferDurationPreset(h.ConnectTimeout, transferConnect),
		ResponseHeader: transferDurationPreset(h.ResponseHeaderTimeout, transferLong),
		StreamIdle:     transferDurationPreset(h.StreamIdleTimeout, transferLong),
	}
	if h.DisableCompression != nil {
		p.Compression = "automatic"
		if *h.DisableCompression {
			p.Compression = "transparent"
		}
	}
	// Any remaining HTTP overrides are outside the anonymous presets.
	h.ConnectTimeout, h.ResponseHeaderTimeout, h.StreamIdleTimeout, h.DisableCompression = Duration{}, Duration{}, Duration{}, nil
	if h != (HTTPConfig{}) || !p.valid() {
		s.require("custom_service_policy_unsupported", "")
		return
	}
	if p != (transferServicePolicy{}) {
		s.Policy = &p
	}
}

func (p transferServicePolicy) valid() bool {
	return validTransferPreset(p.Connect, transferConnect) && validTransferPreset(p.ResponseHeader, transferLong) &&
		validTransferPreset(p.StreamIdle, transferLong) && (p.Compression == "" || p.Compression == "automatic" || p.Compression == "transparent")
}

func (p transferServicePolicy) config() HTTPConfig {
	c := HTTPConfig{ConnectTimeout: transferConnect[p.Connect], ResponseHeaderTimeout: transferLong[p.ResponseHeader], StreamIdleTimeout: transferLong[p.StreamIdle]}
	if p.Compression != "" {
		c.DisableCompression = boolPtr(p.Compression == "transparent")
	}
	return c
}

func projectTemplateRoute(s *transferService, r *transferRoute) {
	p := transferRoutePolicy{
		Connect:        transferDurationPreset(r.ConnectTimeout, transferConnect),
		ResponseHeader: transferDurationPreset(r.ResponseHeaderTimeout, transferLong),
		Body:           "unlimited", Failure: "channel_default",
	}
	switch r.MaxBodyBytes {
	case 0:
	case 2 << 20:
		p.Body = "small"
	default:
		p.Body = "custom"
	}
	if r.FailureStatuses != nil {
		statuses := *r.FailureStatuses
		switch {
		case len(statuses) == 0:
			p.Failure = "none"
		case len(statuses) == 1 && statuses[0] == 524:
			p.Failure = "cloudflare_edge"
		default:
			p.Failure = "custom"
		}
	}
	if !p.valid() {
		s.require("custom_route_policy_unsupported", r.ID)
		p = transferRoutePolicy{Body: "unlimited", Failure: "channel_default"}
	}
	r.Policy = &p
	r.Priority, r.ConnectTimeout, r.ResponseHeaderTimeout, r.MaxBodyBytes, r.FailureStatuses = nil, Duration{}, Duration{}, 0, nil

	probe := &r.Probe
	probe.TimeoutPolicy = "channel_default"
	if probe.TimeoutSource != "channel_default" {
		probe.TimeoutPolicy = transferDurationPreset(probe.Timeout, transferProbeTO)
	}
	if probe.Type == "http" {
		switch probe.ExpectStatus {
		case 0:
			probe.ExpectPolicy = "default"
		case 200:
			probe.ExpectPolicy = "ok"
		case 204:
			probe.ExpectPolicy = "no_content"
		default:
			probe.ExpectPolicy = "custom"
		}
	}
	if !probe.validTemplatePolicy() {
		s.require("custom_probe_policy_unsupported", r.ID)
		probe.TimeoutPolicy = "channel_default"
		if probe.Type == "http" {
			probe.ExpectPolicy = "default"
		}
	}
	probe.Timeout, probe.TimeoutSource, probe.ExpectStatus = Duration{}, "", 0
}

func (p transferRoutePolicy) valid() bool {
	return validTransferPreset(p.Connect, transferConnect) && validTransferPreset(p.ResponseHeader, transferLong) &&
		(p.Body == "unlimited" || p.Body == "small") &&
		(p.Failure == "channel_default" || p.Failure == "none" || p.Failure == "cloudflare_edge")
}

func (p transferProbe) validTemplatePolicy() bool {
	if p.TimeoutPolicy != "channel_default" && transferProbeTO[p.TimeoutPolicy].Duration == 0 {
		return false
	}
	if p.Type == "tcp_connect" {
		return p.ExpectPolicy == ""
	}
	return p.ExpectPolicy == "default" || p.ExpectPolicy == "ok" || p.ExpectPolicy == "no_content"
}

func (r transferRoute) withTemplatePolicy(index int) transferRoute {
	priority := (index + 1) * 10
	r.Priority = &priority
	p := r.Policy
	r.ConnectTimeout, r.ResponseHeaderTimeout = transferConnect[p.Connect], transferLong[p.ResponseHeader]
	if p.Body == "small" {
		r.MaxBodyBytes = 2 << 20
	}
	if p.Failure != "channel_default" {
		codes := failureStatuses{}
		if p.Failure == "cloudflare_edge" {
			codes = append(codes, 524)
		}
		r.FailureStatuses = &codes
	}
	r.Probe.TimeoutSource = "line_explicit"
	r.Probe.Timeout = transferProbeTO[r.Probe.TimeoutPolicy]
	if r.Probe.TimeoutPolicy == "channel_default" {
		r.Probe.TimeoutSource = "channel_default"
		r.Probe.Timeout = transferChannelProbe(r.Probe.Type, r.Kind)
	}
	switch r.Probe.ExpectPolicy {
	case "ok":
		r.Probe.ExpectStatus = 200
	case "no_content":
		r.Probe.ExpectStatus = 204
	}
	return r
}

func transferChannelProbe(probeType, kind string) Duration {
	return resolveLinePolicy(&Config{}, UpstreamConfig{Kind: kind, Probe: ProbeConfig{Type: probeType}}).ProbeTimeout
}
