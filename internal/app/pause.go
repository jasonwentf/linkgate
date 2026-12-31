package app

import (
	"fmt"
	"net/http"
	"time"
)

type runtimeToggleResult uint8

const (
	toggleOK runtimeToggleResult = iota
	toggleMissing
	toggleConfiguredDisabled
)

// toggleAtRevision follows the writer-lock → publication-gate order. An
// optional editing baseline is checked before looking up the live line.
func (a *AdminServer) toggleAtRevision(revision, group, name string, enabled bool) (runtimeToggleResult, error) {
	if revision != "" {
		m := a.manager
		if m == nil {
			return toggleMissing, &APIError{http.StatusServiceUnavailable, "配置管理器未就绪"}
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if err := m.checkRevision(revision); err != nil {
			return toggleMissing, err
		}
	}
	a.gate.Lock()
	defer a.gate.Unlock()
	result := a.store.SetEnabled(group, name, enabled)
	if result == toggleOK {
		a.events.Add(Event{Level: "info", Kind: "config", Group: group, Upstream: name,
			Message: fmt.Sprintf("线路运行时%s（不修改配置文件）", map[bool]string{true: "恢复", false: "暂停"}[enabled])})
	}
	return result, nil
}

// SetEnabled changes effective runtime eligibility without writing configuration.
func (s *Store) SetEnabled(group, name string, enabled bool) runtimeToggleResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt := s.get(group, name)
	if rt == nil {
		return toggleMissing
	}
	if enabled && !rt.ConfiguredEnabled {
		return toggleConfiguredDisabled
	}
	if rt.Enabled == enabled {
		return toggleOK
	}
	rt.Enabled = enabled
	rt.enableRevision++
	if enabled {
		rt.Status = StatusUnknown
		rt.ConsecutiveFailures = 0
		rt.ConsecutiveSuccesses = 0
		rt.ProbeFailures = 0
		rt.ProbeSuccesses = 0
	} else {
		rt.Status = StatusDisabled
	}
	return toggleOK
}

// groupEligibility reads the entire group and its generation under one lock.
// Arrival can read its own (possibly retired) dispatch; live selection cannot.
func (s *Store) groupEligibility(g *groupRuntime, arrival bool) (map[string]lineSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	live := s.table == g.state && s.cfg == g.cfg
	if !arrival && !live {
		return nil, false
	}
	out := make(map[string]lineSnapshot, len(g.upstreams))
	for _, up := range g.upstreams {
		if rt := g.state.line(g.name, up.cfg.Name); rt != nil {
			out[up.cfg.Name] = lineSnapshot{rt.Enabled, rt.Enabled && rt.Status != StatusUnhealthy, rt.enableRevision}
		}
	}
	return out, live
}

// probeTicket ties a result to its generation and enable interval. A manual
// probe that started disabled is diagnostic-only even if the line later resumes.
type probeTicket struct {
	table    *stateTable
	revision uint64
	enabled  bool
}

func (s *Store) periodicProbeState(cfg *Config, group, name string) (HealthStatus, time.Time, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if rt := s.get(group, name); s.cfg == cfg && rt != nil && rt.Enabled {
		return rt.Status, rt.LastProbeAt, true
	}
	return StatusUnknown, time.Time{}, false
}

func (s *Store) admitProbe(cfg *Config, group, name string, manual bool) (probeTicket, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt := s.get(group, name)
	if s.cfg != cfg || rt == nil || (!manual && !rt.Enabled) {
		return probeTicket{}, false
	}
	return probeTicket{s.table, rt.enableRevision, rt.Enabled}, true
}

func (s *Store) finishProbe(ticket probeTicket, group, name string, result ProbeResult, manual bool) (prev, now HealthStatus, live bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.table != ticket.table {
		return
	}
	rt := s.get(group, name)
	live = ticket.enabled && rt.Enabled && rt.enableRevision == ticket.revision
	if !manual && !live {
		return
	}
	prev = rt.Status
	s.recordProbeLocked(rt, result, manual, live)
	return prev, rt.Status, live
}
