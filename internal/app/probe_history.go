package app

import (
	"slices"
	"time"
)

const probeHistoryCapacity = 240
const probeWindowDuration = time.Hour

const (
	probeOK = 1 << iota
	probeReach
	probeManual
)

var probeClasses = [...]string{"other", "healthy", "auth", "notfound", "server_error", "unreachable"}
var probeReasons = [...]string{
	"other", "", "timeout", "dns", "connect", "canceled", "configuration", "http_status", "tls",
	string(CertificateReasonHostnameMismatch), string(CertificateReasonExpired), string(CertificateReasonNotYetValid),
	string(CertificateReasonValidityInvalid), string(CertificateReasonInvalid), string(CertificateReasonSelfSignedLeaf),
	string(CertificateReasonUnknownAuthority), string(CertificateReasonVerificationFailed),
}

// At 32 bytes per sample, one ring uses about 7.5 KiB per line (75 KiB for ten).
// Class and reason are codes from fixed vocabularies, never upstream text.
type probeSample struct {
	seq                  uint64
	unixNano, latencyMS  int64
	httpStatus           uint16
	class, reason, flags uint8
}

type probeRing struct {
	samples      [probeHistoryCapacity]probeSample
	start, count int
}

type ProbeObservation struct {
	Seq        uint64    `json:"seq"`
	Time       time.Time `json:"time"`
	OK         bool      `json:"ok"`
	Reach      bool      `json:"reach"`
	Class      string    `json:"class"`
	HTTPStatus int       `json:"http_status"`
	LatencyMS  int64     `json:"latency_ms"`
	Reason     string    `json:"reason"`
	Source     string    `json:"source"`
}

func (r *probeRing) add(seq uint64, at time.Time, result ProbeResult, manual bool) {
	reason := result.historyReason
	if result.OK {
		reason = ""
	} else if result.Reason != "" {
		reason = result.Reason
	} else if result.Reach {
		reason = "http_status"
	} else if reason == "" {
		reason = "other"
	}
	sample := probeSample{seq: seq, unixNano: at.UnixNano(), latencyMS: result.LatencyMS, httpStatus: uint16(result.HTTPStatus),
		class: uint8(max(0, slices.Index(probeClasses[:], result.Class))), reason: uint8(max(0, slices.Index(probeReasons[:], reason)))}
	if result.OK {
		sample.flags |= probeOK
	}
	if result.Reach {
		sample.flags |= probeReach
	}
	if manual {
		sample.flags |= probeManual
	}
	r.samples[(r.start+r.count)%len(r.samples)] = sample
	if r.count == len(r.samples) {
		r.start = (r.start + 1) % len(r.samples)
	} else {
		r.count++
	}
}

func (r *probeRing) at(i int) probeSample {
	return r.samples[(r.start+i)%len(r.samples)]
}

func (s probeSample) observation() ProbeObservation {
	source := "periodic"
	if s.flags&probeManual != 0 {
		source = "manual"
	}
	return ProbeObservation{Seq: s.seq, Time: time.Unix(0, s.unixNano).UTC(), OK: s.flags&probeOK != 0, Reach: s.flags&probeReach != 0,
		Class: probeClasses[s.class], HTTPStatus: int(s.httpStatus), LatencyMS: s.latencyMS, Reason: probeReasons[s.reason], Source: source}
}

type ProbeWindow struct {
	Since       time.Time `json:"since"`
	Total       int       `json:"total"`
	Failed      int       `json:"failed"`
	SuccessRate *float64  `json:"success_rate"`
	P50MS       *float64  `json:"p50_ms"`
	P95MS       *int64    `json:"p95_ms"`
}

func (r *probeRing) window(since time.Time) ProbeWindow {
	w := ProbeWindow{Since: since}
	cutoff := since.UnixNano()
	var latencies [probeHistoryCapacity]int64
	for i := range r.count {
		s := r.at(i)
		if s.unixNano < cutoff {
			continue
		}
		if s.flags&probeOK == 0 {
			w.Failed++
		}
		latencies[w.Total] = s.latencyMS
		w.Total++
	}
	if w.Total > 0 {
		slices.Sort(latencies[:w.Total])
		successRate := float64(w.Total-w.Failed) / float64(w.Total)
		p50 := (float64(latencies[(w.Total-1)/2]) + float64(latencies[w.Total/2])) / 2
		p95 := latencies[(w.Total*95+99)/100-1] // nearest rank, one-based
		w.SuccessRate, w.P50MS, w.P95MS = &successRate, &p50, &p95
	}
	return w
}

type probePage struct {
	Probes  []ProbeObservation `json:"probes"`
	LastSeq uint64             `json:"last_seq"`
	HasMore bool               `json:"has_more"`
}

// Initial reads return the newest page. With a cursor (including zero), return
// the oldest matching samples after it so the caller never skips a page.
func (s *Store) queryProbes(group, name string, since time.Time, after *uint64, limit int) (probePage, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt := s.get(group, name)
	if rt == nil {
		return probePage{}, false
	}
	r := &rt.probes
	page := probePage{Probes: make([]ProbeObservation, 0, min(limit, r.count))}
	cutoff := since.UnixNano()
	matches := func(sample probeSample) bool { return since.IsZero() || sample.unixNano >= cutoff }
	if after == nil {
		for i := r.count - 1; i >= 0 && len(page.Probes) < limit; i-- {
			if sample := r.at(i); matches(sample) {
				page.Probes = append(page.Probes, sample.observation())
			}
		}
		slices.Reverse(page.Probes)
	} else {
		page.LastSeq = *after
		for i := range r.count {
			if sample := r.at(i); sample.seq > *after && matches(sample) {
				if len(page.Probes) == limit {
					page.HasMore = true
					break
				}
				page.Probes = append(page.Probes, sample.observation())
			}
		}
	}
	if n := len(page.Probes); n > 0 {
		page.LastSeq = page.Probes[n-1].Seq
	}
	return page, true
}
