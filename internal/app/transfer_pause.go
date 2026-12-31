package app

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Use endpoint identity, not group/route names, path, headers, or TLS settings.
// No DNS or dialing: different DNS aliases cannot be inferred in pure preview.
func transferEndpoint(u UpstreamConfig) string {
	base, err := u.Base()
	if err != nil {
		return ""
	}
	host := strings.TrimRight(strings.ToLower(base.Hostname()), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		if ip.IsLoopback() {
			host = "localhost"
		} else {
			host = ip.String()
		}
	}
	port := base.Port()
	if port == "" {
		port = "80"
		if base.Scheme == "https" {
			port = "443"
		}
	} else if n, err := strconv.Atoi(port); err == nil {
		port = strconv.Itoa(n)
	}
	return net.JoinHostPort(host, port)
}

type transferPauseLine struct {
	change uint64
	paused bool
}

type transferPauseSnapshot map[string][]transferPauseLine

// Call under the writer lock so that the configuration generation is stable.
// The caller deciding publication also holds the gate, which is shared by all
// runtime pause/resume operations. Per-line epochs catch pause then resume.
func (s *Store) transferPauses(cfg *Config) transferPauseSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(transferPauseSnapshot)
	for _, g := range cfg.Groups {
		for _, u := range g.Upstreams {
			rt := s.table.line(g.Name, u.Name)
			if rt == nil || !rt.ConfiguredEnabled {
				continue
			}
			key := transferEndpoint(u)
			if key != "" {
				out[key] = append(out[key], transferPauseLine{rt.enableRevision, !rt.Enabled})
			}
		}
	}
	return out
}

func (s transferPauseSnapshot) paused(u UpstreamConfig) bool {
	for _, line := range s[transferEndpoint(u)] {
		if line.paused {
			return true
		}
	}
	return false
}
