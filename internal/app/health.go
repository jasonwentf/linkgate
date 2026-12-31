package app

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"
)

// HealthMonitor 周期性地探测每条线路。
//
// 注意：主动探针只能回答“这条线路现在能不能完成一次 HTTP 往返”。
// 它无法覆盖“TCP 连着但对端不响应”的极端情况——那类问题靠真实请求的超时
// 和被动失败计数来兜底，所以 engine 里的失败回写同样会改变健康状态。
type HealthMonitor struct {
	mu     sync.RWMutex
	cfg    *Config
	store  *Store
	events *EventLog
	log    *slog.Logger

	gate   *sync.RWMutex
	cancel context.CancelFunc
	done   chan struct{}

	probeFailures map[[2]string]probeFailureLog
}

type probeFailureLog struct {
	class      string
	reason     string
	httpStatus int
	count      int
}

func NewHealthMonitor(cfg *Config, store *Store, events *EventLog, logger *slog.Logger) *HealthMonitor {
	return &HealthMonitor{cfg: cfg, store: store, events: events, log: logger, done: make(chan struct{}), gate: &sync.RWMutex{}}
}

func (m *HealthMonitor) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	defer close(m.done)

	// 即使启动时健康检查是关闭的，也要保留调度循环：热加载打开后要能生效。
	m.probeAll(ctx)

	for {
		cfg := m.currentConfig()
		interval := cfg.Health.Interval.Or(15 * time.Second)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
			m.probeAll(ctx)
		}
	}
}

func (m *HealthMonitor) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-m.done:
	case <-time.After(3 * time.Second):
	}
}

func (m *HealthMonitor) Update(cfg *Config) {
	m.mu.Lock()
	m.cfg = cfg
	m.probeFailures = nil
	m.mu.Unlock()
}

func (m *HealthMonitor) currentConfig() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *HealthMonitor) probeAll(ctx context.Context) {
	m.gate.RLock()
	cfg := m.currentConfig()
	m.gate.RUnlock()
	if !cfg.Health.Enabled {
		return
	}
	var wg sync.WaitGroup
	for gi := range cfg.Groups {
		g := &cfg.Groups[gi]
		for ui := range g.Upstreams {
			u := g.Upstreams[ui]
			status, lastProbe, eligible := m.store.periodicProbeState(cfg, g.Name, u.Name)
			if !eligible {
				continue
			}
			// Already-failed lines keep their existing cooldown path; suppression
			// only applies to a currently healthy line with fresh qualified traffic.
			if status == StatusUnhealthy {
				if !lastProbe.IsZero() && time.Since(lastProbe) < cfg.Health.Cooldown.Or(20*time.Second) {
					continue
				}
			} else if cfg.Health.SuppressOnRecentSuccess || u.Probe.SuppressOnRecentSuccess != nil && *u.Probe.SuppressOnRecentSuccess {
				if m.store.ShouldSuppressProbe(cfg, g.Name, u, time.Now()) {
					continue
				}
			}
			wg.Add(1)

			go func(group string, up UpstreamConfig) {
				defer wg.Done()
				m.probeOne(ctx, cfg, group, up, false)
			}(g.Name, u)
		}
	}
	wg.Wait()
}

// ProbeResult separates transport reachability from the configured health expectation.
// Class describes the HTTP response, independently of OK (expect_status).
type ProbeResult struct {
	OK              bool                 `json:"ok"`
	Reach           bool                 `json:"reach"`
	Class           string               `json:"class"`
	HTTPStatus      int                  `json:"http_status"`
	LatencyMS       int64                `json:"latency_ms"`
	Error           string               `json:"error"`
	Reason          string               `json:"reason,omitempty"`
	EffectivePolicy *EffectiveLinePolicy `json:"effective_policy,omitempty"`
	latency         time.Duration
	historyReason   string // non-certificate category, kept out of the legacy result JSON
}

func unreachableProbe(latency time.Duration, msg string) ProbeResult {
	return ProbeResult{Class: "unreachable", LatencyMS: latency.Milliseconds(), latency: latency, Error: redactURLText(msg), historyReason: "configuration"}
}

func unreachableProbeError(latency time.Duration, err error) ProbeResult {
	reason := certificateErrorReason(err)
	result := unreachableProbe(latency, formatUpstreamError(err, reason))
	result.Reason = reason
	if reason == "" {
		result.historyReason = probeTransportReason(err)
	}
	return result
}

func probeTransportReason(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	var opErr *net.OpError
	var tlsHeader tls.RecordHeaderError
	var tlsAlert tls.AlertError
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.As(err, &dnsErr):
		return "dns"
	case errors.As(err, &tlsHeader), errors.As(err, &tlsAlert):
		return "tls"
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return "connect"
	default:
		return "other"
	}
}

func responseClass(code int) string {
	switch {
	case code >= 200 && code < 400:
		return "healthy"
	case code == 401 || code == 403:
		return "auth"
	case code == 404:
		return "notfound"
	case code >= 500 && code < 600:
		return "server_error"
	default:
		return "other"
	}
}

// ProbeNow retains the original Go caller contract; the API uses the detailed result.
func (m *HealthMonitor) ProbeNow(group, name string) (bool, time.Duration, string) {
	r := m.ProbeNowResult(group, name)
	return r.OK, r.latency, r.Error
}

func (m *HealthMonitor) ProbeNowResult(group, name string) ProbeResult {
	m.gate.RLock()
	cfg := m.currentConfig()
	m.gate.RUnlock()
	g := cfg.Group(group)
	if g == nil {
		return unreachableProbe(0, "未知的线路组")
	}
	u := findUpstream(g, name)
	if u == nil {
		return unreachableProbe(0, "未知的线路")
	}
	return m.probeOne(context.Background(), cfg, group, *u, true)
}

// Probe dispatch is independent from the forwarding engine.
// HTTP tests application reachability; tcp_connect tests only a dial.
type healthProbe interface {
	Run(context.Context, *Config, *GroupConfig, UpstreamConfig, ProbeConfig) ProbeResult
}
type httpHealthProbe struct{}
type tcpConnectProbe struct{}

func effectiveProbe(cfg *Config, u UpstreamConfig) (ProbeConfig, EffectiveLinePolicy) {
	policy := resolveLinePolicy(cfg, u)
	p := cfg.Health.Probe
	p.Type = effectiveProbeType(cfg, u)
	p.Timeout = policy.ProbeTimeout
	if p.Path == "" {
		p.Path = cfg.Health.ProbePath
	}
	if p.Method == "" {
		p.Method = cfg.Health.ProbeMethod
	}
	if p.ExpectStatus == 0 {
		p.ExpectStatus = cfg.Health.ExpectStatus
	}
	if u.HealthPath != "" {
		p.Path = u.HealthPath
	}
	if u.Probe.Path != "" {
		p.Path = u.Probe.Path
	}
	if u.Probe.Method != "" {
		p.Method = u.Probe.Method
	}
	if u.Probe.ExpectStatus != 0 {
		p.ExpectStatus = u.Probe.ExpectStatus
	}
	return p, policy
}

func (m *HealthMonitor) probeOne(ctx context.Context, cfg *Config, group string, u UpstreamConfig, manual bool) ProbeResult {
	p, policy := effectiveProbe(cfg, u)
	var probe healthProbe = httpHealthProbe{}
	if p.Type == "tcp_connect" {
		probe = tcpConnectProbe{}
	}
	g := cfg.Group(group)
	if g == nil {
		return unreachableProbe(0, "未知线路组")
	}
	// A cycle may have queued this worker before pause or reload. Recheck at
	// admission, but never hold the publication gate across network I/O.
	m.gate.RLock()
	var ticket probeTicket
	var admitted bool
	if cfg == m.currentConfig() {
		ticket, admitted = m.store.admitProbe(cfg, group, u.Name, manual)
	}
	m.gate.RUnlock()
	if !admitted {
		return unreachableProbe(0, "线路状态已变更，未执行探测")
	}
	result := probe.Run(ctx, cfg, g, u, p)
	result.EffectivePolicy = &policy
	result.Error = redactURLText(result.Error)
	m.gate.RLock()
	defer m.gate.RUnlock()
	if cfg != m.currentConfig() {
		return result
	}
	prev, now, live := m.store.finishProbe(ticket, group, u.Name, result, manual)
	if !live {
		return result
	}
	if prev != now {
		level := "info"
		if now == StatusUnhealthy {
			level = "warn"
		}
		m.events.Add(Event{Level: level, Kind: "health", Group: group, Upstream: u.Name, DurationMS: result.LatencyMS, Status: result.HTTPStatus,
			Message: fmt.Sprintf("线路状态 %s → %s（%s，%s）", prev, now, p.Type, result.Class)})
	}
	m.logProbeResult(ctx, group, u.Name, result, prev != now)
	return result
}

// Only a new failure reason or health transition needs a warning. Keep repeats
// at debug level and summarize the failed run when a probe next succeeds.
func (m *HealthMonitor) logProbeResult(ctx context.Context, group, name string, result ProbeResult, changed bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := [2]string{group, name}
	previous := m.probeFailures[key]
	attrs := []any{"group", group, "upstream", name, "reach", result.Reach, "class", result.Class,
		"http_status", result.HTTPStatus, "reason", result.Reason, "error", result.Error, "latency_ms", result.LatencyMS}
	if result.OK {
		if previous.count > 0 {
			delete(m.probeFailures, key)
			m.log.InfoContext(ctx, "probe recovered", append(attrs, "consecutive_failures", previous.count)...)
		}
		return
	}
	if m.probeFailures == nil {
		m.probeFailures = make(map[[2]string]probeFailureLog)
	}
	reason := result.Reason
	if reason == "" {
		reason = result.Error
	}
	current := probeFailureLog{class: result.Class, reason: reason, httpStatus: result.HTTPStatus, count: previous.count + 1}
	m.probeFailures[key] = current
	level := slog.LevelDebug
	if previous.count == 0 || previous.class != current.class || previous.reason != current.reason || previous.httpStatus != current.httpStatus || changed {
		level = slog.LevelWarn
	}
	m.log.Log(ctx, level, "probe unhealthy", append(attrs, "consecutive_failures", current.count)...)
}

var errProbeBudgetExhausted = errors.New("probe total budget exhausted")

func probeBudgetExhausted(latency, timeout time.Duration) ProbeResult {
	result := unreachableProbe(latency, fmt.Sprintf("context deadline exceeded (probe total budget %s exhausted)", timeout))
	result.historyReason = "timeout"
	return result
}

// The probe context owns the total deadline. A phase may impose an earlier
// limit, but must not start a timer at the same duration as the total budget.
func probeStageTimeout(stage, budget time.Duration) time.Duration {
	if stage > 0 && stage < budget {
		return stage
	}
	return 0
}

func (httpHealthProbe) Run(ctx context.Context, cfg *Config, g *GroupConfig, u UpstreamConfig, p ProbeConfig) ProbeResult {
	base, err := g.upstreamBase(u)
	if err != nil {
		return unreachableProbe(0, err.Error())
	}
	path, err := probeRequestPath(g.PathMode, p.Path)
	if err != nil {
		return unreachableProbe(0, "探测路径 "+err.Error())
	}
	// Probe paths are relative to the same upstream base, never to the client strip_prefix.
	target := (requestPathPolicy{segments: g.PathMode == pathModeSegments}).target(base, path)
	method := p.Method
	if method == "" {
		method = "GET"
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), nil)
	if err != nil {
		return unreachableProbe(0, err.Error())
	}
	if u.Host != "" && !u.KeepClientHost {
		req.Host = u.Host
	}
	for k, v := range g.AddHeaders {
		req.Header.Set(k, v)
	}
	for k, v := range u.Headers {
		req.Header.Set(k, v)
	}
	h := cfg.EffectiveHTTP(g)
	timeout := p.Timeout.Or(3 * time.Second)
	connect := probeStageTimeout(u.ConnectTimeout.Or(h.ConnectTimeout.Or(2*time.Second)), timeout)
	tlsConfig, err := lineTLSConfig(u)
	if err != nil {
		return unreachableProbeError(0, err)
	}
	tr := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: connect}).DialContext,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   probeStageTimeout(h.TLSHandshakeTimeout.Or(5*time.Second), timeout),
		ResponseHeaderTimeout: probeStageTimeout(u.ResponseHeaderTimeout.Or(h.ResponseHeaderTimeout.Duration), timeout),
		DisableKeepAlives:     true, DisableCompression: compressionDisabled(h)}
	defer tr.CloseIdleConnections()
	// Client.Do parses Location before invoking CheckRedirect, so even
	// ErrUseLastResponse can lose a received 3xx response to a malformed URL.
	// One RoundTrip never follows or parses redirects; the context bounds it.
	start := time.Now()
	ctx, cancel := context.WithTimeoutCause(req.Context(), timeout, errProbeBudgetExhausted)
	defer cancel()
	req = req.WithContext(ctx)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		latency := time.Since(start)
		if errors.Is(err, errProbeBudgetExhausted) {
			return probeBudgetExhausted(latency, timeout)
		}
		return unreachableProbeError(latency, err)
	}
	defer resp.Body.Close()
	// Response headers alone prove reachability. Reading a body would falsely
	// report unreachable when an otherwise valid HTTP endpoint streams or stalls.
	latency := time.Since(start)
	ok := resp.StatusCode >= 200 && resp.StatusCode < 400
	if p.ExpectStatus > 0 {
		ok = resp.StatusCode == p.ExpectStatus
	}
	result := ProbeResult{OK: ok, Reach: true, Class: responseClass(resp.StatusCode), HTTPStatus: resp.StatusCode, LatencyMS: latency.Milliseconds(), latency: latency}
	if !ok {
		result.Error = fmt.Sprintf("HTTP %d（未满足健康期望）", resp.StatusCode)
	}
	return result
}

func (tcpConnectProbe) Run(ctx context.Context, cfg *Config, g *GroupConfig, u UpstreamConfig, p ProbeConfig) ProbeResult {
	base, err := g.upstreamBase(u)
	if err != nil {
		return unreachableProbe(0, err.Error())
	}
	port := base.Port()
	if port == "" {
		port = "80"
		if base.Scheme == "https" {
			port = "443"
		}
	}
	h := cfg.EffectiveHTTP(g)
	timeout := p.Timeout.Or(3 * time.Second)
	start := time.Now()
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, errProbeBudgetExhausted)
	defer cancel()
	if connect := probeStageTimeout(u.ConnectTimeout.Or(h.ConnectTimeout.Or(2*time.Second)), timeout); connect > 0 {
		var cancelConnect context.CancelFunc
		ctx, cancelConnect = context.WithTimeout(ctx, connect)
		defer cancelConnect()
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(base.Hostname(), port))
	latency := time.Since(start)
	if err != nil {
		// DialContext can return a wrapped deadline error instead of the cause.
		// This context retains the winning cause even if the total deadline later expires.
		if errors.Is(err, context.DeadlineExceeded) && context.Cause(ctx) == errProbeBudgetExhausted {
			return probeBudgetExhausted(latency, timeout)
		}
		return unreachableProbeError(latency, err)
	}
	_ = conn.Close()
	return ProbeResult{OK: true, Reach: true, Class: "healthy", LatencyMS: latency.Milliseconds(), latency: latency}
}
