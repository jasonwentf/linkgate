package app

import (
	"strings"
	"time"
)

const legacyProbeDefault = 3 * time.Second

// EffectiveLinePolicy is the immutable, resolved policy consumed by probes,
// forwarding, status snapshots, and the doctor command.
//
// Probe timeout source is one of line_explicit, global, or channel_default.
// Failure-status source is line_explicit or channel_default.
type EffectiveLinePolicy struct {
	ProbeTimeout          Duration `json:"probe_timeout" yaml:"-"`
	ProbeTimeoutSource    string   `json:"probe_timeout_source" yaml:"-"`
	FailureStatuses       []int    `json:"failure_statuses" yaml:"-"`
	FailureStatusesSource string   `json:"failure_statuses_source" yaml:"-"`
}

type probeChannelDefaults struct {
	http time.Duration
	cf   time.Duration
	tcp  time.Duration
}

var standardProbeDefaults = probeChannelDefaults{
	http: 3 * time.Second,
	cf:   8 * time.Second,
	tcp:  3 * time.Second,
}

func effectiveProbeType(cfg *Config, u UpstreamConfig) string {
	t := cfg.Health.Probe.Type
	if u.Probe.Type != "" {
		t = u.Probe.Type
	}
	if t == "" {
		t = "http"
	}
	return t
}

func resolveLinePolicy(cfg *Config, u UpstreamConfig) EffectiveLinePolicy {
	return resolveLinePolicyWithDefaults(cfg, u, standardProbeDefaults)
}

func resolveLinePolicyWithDefaults(cfg *Config, u UpstreamConfig, defaults probeChannelDefaults) EffectiveLinePolicy {
	typeName := effectiveProbeType(cfg, u)
	policy := EffectiveLinePolicy{}
	switch {
	case u.Probe.Timeout.Duration > 0:
		policy.ProbeTimeout = u.Probe.Timeout
		policy.ProbeTimeoutSource = "line_explicit"
	case cfg.Health.Probe.Timeout.Duration > 0:
		policy.ProbeTimeout = cfg.Health.Probe.Timeout
		policy.ProbeTimeoutSource = "global"
	case cfg.Health.Timeout.Duration > 0 && cfg.Health.Timeout.Duration != legacyProbeDefault:
		policy.ProbeTimeout = cfg.Health.Timeout
		policy.ProbeTimeoutSource = "global"
	default:
		timeout := defaults.http
		if typeName == "tcp_connect" {
			timeout = defaults.tcp
		} else if stringsEqualFoldTrim(u.Kind, "cf") {
			timeout = defaults.cf
		}
		policy.ProbeTimeout = Duration{timeout}
		policy.ProbeTimeoutSource = "channel_default"
	}

	if u.FailureStatuses != nil {
		policy.FailureStatuses = append([]int{}, u.FailureStatuses...)
		policy.FailureStatusesSource = "line_explicit"
	} else {
		policy.FailureStatuses = []int{}
		if stringsEqualFoldTrim(u.Kind, "cf") {
			policy.FailureStatuses = []int{524}
		}
		policy.FailureStatusesSource = "channel_default"
	}
	return policy
}

// EffectiveLinePolicy returns a detached copy of the resolved policy for one route.
func (c *Config) EffectiveLinePolicy(u UpstreamConfig) EffectiveLinePolicy {
	return resolveLinePolicy(c, u)
}

func stringsEqualFoldTrim(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), b)
}
