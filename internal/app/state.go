package app

import (
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// HealthStatus 是面板上展示的线路状态。
type HealthStatus string

const (
	StatusUnknown   HealthStatus = "unknown"
	StatusHealthy   HealthStatus = "healthy"
	StatusUnhealthy HealthStatus = "unhealthy"
	StatusDisabled  HealthStatus = "disabled"
)

// Thresholds 控制健康状态机。主动探针和真实请求共用同一套阈值。
type Thresholds struct {
	FailThreshold    int
	RecoverThreshold int
}

// UpstreamState 是单条线路的实时状态与计数。字段均为只读快照语义。
type UpstreamState struct {
	Group             string       `json:"group"`
	Name              string       `json:"name"`
	URL               string       `json:"url"`
	Priority          int          `json:"priority"`
	Status            HealthStatus `json:"status"`
	ConfiguredEnabled bool         `json:"configured_enabled"`
	Enabled           bool         `json:"enabled"` // effective eligibility: configured and not paused
	Comment           string       `json:"comment,omitempty"`
	Kind              string       `json:"kind,omitempty"`

	// TLSInsecureSkipVerify reports whether peer identity verification is disabled for this generation.
	TLSInsecureSkipVerify bool `json:"tls_insecure_skip_verify"`

	// Consecutive* 只统计真实请求；Probe* 只统计主动探针。
	// 两边分开累计；只有真正恢复 healthy 时才清理跨来源的失败计数。
	ConsecutiveFailures  int `json:"consecutive_failures"`
	ConsecutiveSuccesses int `json:"consecutive_successes"`
	ProbeFailures        int `json:"probe_failures"`
	ProbeSuccesses       int `json:"probe_successes"`

	DownSince time.Time `json:"down_since,omitempty"`
	UpSince   time.Time `json:"up_since,omitempty"`
	// LastSuccessAt is the latest success that does not leave a current request
	// failure unresolved. Older clients use it to distinguish historical errors.
	LastSuccessAt time.Time `json:"last_success_at,omitempty"`
	// LastObservedSuccessAt is the latest successful request or OK probe, including partial recovery.
	LastObservedSuccessAt time.Time `json:"last_observed_success_at,omitzero"`
	// LastQualifiedSuccessAt only tracks fully completed 2xx/3xx real responses
	// that were not classified as a route failure; it does not affect LastSuccessAt.
	LastQualifiedSuccessAt time.Time `json:"last_qualified_success_at,omitzero"`

	Reach            bool                `json:"reach"`
	Class            string              `json:"class"`
	HTTPStatus       int                 `json:"http_status"`
	LastProbeAt      time.Time           `json:"last_probe_at,omitempty"`
	LastProbeOK      bool                `json:"last_probe_ok"`
	LastProbeLatency int64               `json:"last_probe_latency_ms"` // 毫秒
	LastProbeError   string              `json:"last_probe_error,omitempty"`
	LastProbeReason  string              `json:"last_probe_reason,omitempty"`
	EffectivePolicy  EffectiveLinePolicy `json:"effective_policy"`
	ProbeWindow      *ProbeWindow        `json:"probe_window,omitempty"`

	LastRequestAt      time.Time `json:"last_request_at,omitempty"`
	LastRequestLatency int64     `json:"last_request_latency_ms"`
	LastRequestError   string    `json:"last_request_error,omitempty"`
	// LastRequestErrorAt records the last route failure, independently of later requests and probes.
	LastRequestErrorAt time.Time `json:"last_request_error_at,omitzero"`
	LastRequestReason  string    `json:"last_request_reason,omitempty"`
	// LastRequestErrorCurrent stays true until a successful request on a usable
	// line or a recovery clears the failure period, without erasing the error.
	LastRequestErrorCurrent bool `json:"last_request_error_current"`

	RequestsOK       uint64          `json:"requests_ok"`
	RequestsFailed   uint64          `json:"requests_failed"`
	RequestBuckets   []RequestBucket `json:"request_buckets"`
	FailoversOut     uint64          `json:"failovers_out"`      // 从这条线路切走的次数
	SelectedTotal    uint64          `json:"selected_total"`     // 被选为本次请求主线路的次数
	SelectedAsBackup uint64          `json:"selected_as_backup"` // 高优先级不可用而启用本条线路的次数
}

func (s UpstreamState) RequestTotal() uint64 { return s.RequestsOK + s.RequestsFailed }

// GroupState 是一个线路组的快照。
type GroupState struct {
	Name      string          `json:"name"`
	Listen    string          `json:"listen"`
	Comment   string          `json:"comment,omitempty"`
	Protocol  string          `json:"protocol,omitempty"`
	UARules   []UARuleConfig  `json:"ua_rules"`
	Upstreams []UpstreamState `json:"upstreams"`
	// Active 是当前会优先选择的线路名。
	Active         string          `json:"active"`
	LastRequestAt  time.Time       `json:"last_request_at"`
	RequestBuckets []RequestBucket `json:"request_buckets"`
}

type upstreamRuntime struct {
	UpstreamState
	// identity 是“这条线路还是不是原来那条”的指纹，见 upstreamIdentity。
	identity       string
	enableRevision uint64 // advanced on effective enable changes within this generation
	probes         probeRing
	requestBuckets requestMinuteRing
}

// stateTable 是某一代配置的整张运行时状态表。
//
// Store 换代时整体替换这张表；旧表不再被任何写路径触碰，因而天然是不可变
// 快照。旧 groupRuntime 持有旧表引用，生命周期随在飞请求——请求只读自己那代
// 的表，不查缓存、也不受后续提交次数影响。
type stateTable struct {
	order    map[string][]string // group -> upstream 名称，按优先级排序
	runtimes map[string]map[string]*upstreamRuntime
	services map[string]*serviceRuntime
}

func (t *stateTable) line(group, name string) *upstreamRuntime {
	if t == nil {
		return nil
	}
	return t.runtimes[group][name]
}

// Store 保存当前代的线路运行时状态，线程安全。
type Store struct {
	mu       sync.RWMutex
	cfg      *Config
	th       Thresholds
	table    *stateTable
	probeSeq uint64 // process-local cursor; never reused across identity changes
}

// NewStore 依据配置创建状态表。
func NewStore(cfg *Config, th Thresholds) *Store {
	s := &Store{}
	s.Load(cfg, th, nil)
	return s
}

// Load builds a new table before publishing it, inheriting counters and pauses
// for unchanged lines. ConfigManager calls it under the shared publication gate.
func (s *Store) Load(cfg *Config, th Thresholds, reload *Store) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// reload 通常就是 s 自己，先取旧表引用再整体替换；旧表随后只读，
	// 仍被旧 groupRuntime / 在飞请求引用着。
	var old *stateTable
	if reload != nil {
		old = reload.table
	}

	newOrder := make(map[string][]string, len(cfg.Groups))
	newRuntimes := make(map[string]map[string]*upstreamRuntime, len(cfg.Groups))
	newServices := make(map[string]*serviceRuntime, len(cfg.Groups))

	for gi := range cfg.Groups {
		g := &cfg.Groups[gi]
		newServices[g.Name] = cloneServiceRuntime(old, g)
		names := sortedUpstreamNames(g)
		newOrder[g.Name] = names
		m := make(map[string]*upstreamRuntime, len(g.Upstreams))
		for _, u := range g.Upstreams {
			st := UpstreamState{
				Group:                 g.Name,
				Name:                  u.Name,
				URL:                   u.URL,
				Priority:              u.PriorityValue(),
				ConfiguredEnabled:     u.IsEnabled(),
				Enabled:               u.IsEnabled(),
				Comment:               u.Comment,
				Kind:                  u.Kind,
				TLSInsecureSkipVerify: u.TLSInsecureSkipVerify,
				Status:                StatusUnknown,
				EffectivePolicy:       resolveLinePolicy(cfg, u),
			}
			if !u.IsEnabled() {
				st.Status = StatusDisabled
			}
			identity := upstreamIdentity(g, u)
			runtime := &upstreamRuntime{identity: identity}
			if old != nil {
				if old := old.line(g.Name, u.Name); old != nil && old.identity == identity {
					// Group/name and identity in adjacent generations define equivalence.
					// A removed line cannot leave a pause behind for a later re-add.
					if st.ConfiguredEnabled && old.ConfiguredEnabled && !old.Enabled {
						st.Enabled = false
						st.Status = StatusDisabled
					}
					runtime.probes = old.probes
					runtime.requestBuckets = old.requestBuckets
					st.RequestsOK = old.RequestsOK
					st.RequestsFailed = old.RequestsFailed
					st.FailoversOut = old.FailoversOut
					st.SelectedTotal = old.SelectedTotal
					st.SelectedAsBackup = old.SelectedAsBackup
					st.Reach, st.Class, st.HTTPStatus = old.Reach, old.Class, old.HTTPStatus
					st.LastProbeLatency = old.LastProbeLatency
					st.LastProbeAt = old.LastProbeAt
					st.LastProbeOK = old.LastProbeOK
					st.LastRequestLatency = old.LastRequestLatency

					st.LastRequestAt = old.LastRequestAt
					st.LastRequestError = old.LastRequestError
					st.LastRequestErrorAt = old.LastRequestErrorAt
					st.LastRequestReason = old.LastRequestReason
					st.LastRequestErrorCurrent = old.LastRequestErrorCurrent
					st.LastSuccessAt = old.LastSuccessAt
					st.LastObservedSuccessAt = old.LastObservedSuccessAt
					st.LastQualifiedSuccessAt = old.LastQualifiedSuccessAt

					st.ProbeFailures = old.ProbeFailures

					st.ProbeSuccesses = old.ProbeSuccesses
					if st.Enabled && old.Status != StatusDisabled {
						st.Status = old.Status
						st.DownSince = old.DownSince
						st.UpSince = old.UpSince
						st.ConsecutiveFailures = old.ConsecutiveFailures
						st.ConsecutiveSuccesses = old.ConsecutiveSuccesses
						st.LastProbeError = old.LastProbeError
						st.LastProbeReason = old.LastProbeReason
					}
				}
			}
			runtime.UpstreamState = st
			m[u.Name] = runtime
		}
		newRuntimes[g.Name] = m
	}

	s.cfg = cfg
	s.th = th
	s.table = &stateTable{order: newOrder, runtimes: newRuntimes, services: newServices}
}

// Config 返回状态表对应的配置代际。配置提交时整体替换，指针即代际。
func (s *Store) Config() *Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

// LineState 读取某一代状态表里一条线路的当前运行时状态。
// 读旧表时同样持 Store 锁：换代表在提交那一刻停止写入，但换代表在被引用的
// 那段时间里仍可能被同代的 Record*/SetEnabled 并发更新，必须与写路径互斥。
func (s *Store) LineState(table *stateTable, group, name string) (enabled bool, status HealthStatus, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt := table.line(group, name)
	if rt == nil {
		return false, StatusUnknown, false
	}
	return rt.Enabled, rt.Status, true
}

// View 返回某一代配置对应的状态表引用。
// engine 把它挂到该代的 groupRuntime 上；之后请求只读这份引用，不按代际
// 回查 Store，因此连续多次提交也不会让旧请求丢失自己那代的状态。
func (s *Store) View(cfg *Config) *stateTable {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cfg != cfg {
		return nil
	}
	return s.table
}

// upstreamIdentity 定义“什么算同一条线路”。
//
// 只有决定请求实际去向与握手身份的字段才进入指纹：URL、Host / keep_client_host、
// TLS 相关设置，以及**最终生效的请求头**（组级 add_headers 与线路级 headers
// 合并，线路级同名键覆盖组级；请求头名按 HTTP 规则大小写不敏感）。其中任何
// 一个变了，就视为一条新线路——旧线路的健康状态与失败计数不能继承，否则改
// 组级 Authorization 之类后新请求会被旧故障连坐，或者旧 healthy 直接盖上来。
//
// 不进入指纹的字段（name、comment、priority、enabled、各类超时、max_body_bytes、
// failure_statuses、probe 配置）只影响调度与展示，不改变请求打到谁、带什么头。
func upstreamIdentity(g *GroupConfig, u UpstreamConfig) string {
	headers := make(map[string]string, len(g.AddHeaders)+len(u.Headers))
	for k, v := range g.AddHeaders {
		headers[http.CanonicalHeaderKey(k)] = v
	}
	for k, v := range u.Headers {
		headers[http.CanonicalHeaderKey(k)] = v // 线路级覆盖组级
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	fmt.Fprintf(&b, "url\x00%s\x00host\x00%s\x00keephost\x00%t\x00insecure\x00%t\x00servername\x00%s\x00tls-ca\x00%s",
		u.URL, u.Host, u.KeepClientHost, u.TLSInsecureSkipVerify, u.TLSServerName, tlsRootsFingerprint(u))
	// segments can change both the forwarded resource and the probe target.
	// Keep omitted and explicit legacy modes identical for existing services.
	if g.PathMode == pathModeSegments {
		fmt.Fprintf(&b, "\x00path_mode\x00%s\x00strip_prefix\x00%s", g.PathMode, strings.TrimSuffix(g.StripPrefix, "/"))
	}
	for _, k := range keys {
		fmt.Fprintf(&b, "\x00h\x00%s\x00%s", k, headers[k])
	}
	return b.String()
}

func sortedUpstreamNames(g *GroupConfig) []string {
	names := make([]string, 0, len(g.Upstreams))
	for _, u := range g.Upstreams {
		names = append(names, u.Name)
	}
	// 按优先级稳定排序（同优先级保持书写顺序）
	for i := 1; i < len(names); i++ {
		for j := i; j > 0; j-- {
			a := findUpstream(g, names[j-1])
			b := findUpstream(g, names[j])
			if a == nil || b == nil || a.PriorityValue() <= b.PriorityValue() {
				break
			}
			names[j-1], names[j] = names[j], names[j-1]
		}
	}
	return names
}

func findUpstream(g *GroupConfig, name string) *UpstreamConfig {
	for i := range g.Upstreams {
		if g.Upstreams[i].Name == name {
			return &g.Upstreams[i]
		}
	}
	return nil
}

// OrderedNames 返回某组按优先级排序的线路名。
func (s *Store) OrderedNames(group string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.table == nil {
		return nil
	}
	out := make([]string, len(s.table.order[group]))
	copy(out, s.table.order[group])
	return out
}

// IsUsable 报告这条线路当前是否可以参与选择。
func (s *Store) IsUsable(group, name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt := s.get(group, name)
	if rt == nil || !rt.Enabled {
		return false
	}
	return rt.Status != StatusUnhealthy
}

// Status 返回单条线路状态。
func (s *Store) Status(group, name string) HealthStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt := s.get(group, name)
	if rt == nil {
		return StatusUnknown
	}
	return rt.Status
}

// Enabled 返回这条线路当前是否参与选择（配置文件与运行时开关都算）。
func (s *Store) Enabled(group, name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rt := s.get(group, name)
	return rt != nil && rt.Enabled
}

// suppressOnRecentSuccess resolves the tri-state throttle switch for a line:
// line probe override, then global health.probe pointer, then top-level
// health switch. An explicit false at any higher level wins.
func suppressOnRecentSuccess(cfg *Config, up UpstreamConfig) bool {
	if up.Probe.SuppressOnRecentSuccess != nil {
		return *up.Probe.SuppressOnRecentSuccess
	}
	if cfg.Health.Probe.SuppressOnRecentSuccess != nil {
		return *cfg.Health.Probe.SuppressOnRecentSuccess
	}
	return cfg.Health.SuppressOnRecentSuccess
}

// ShouldSuppressProbe reports whether a periodic probe may be skipped for this
// line. State and generation checks happen atomically with store reloads.
func (s *Store) ShouldSuppressProbe(cfg *Config, group string, up UpstreamConfig, now time.Time) bool {
	interval := cfg.Health.Interval.Or(15 * time.Second)
	maxProbeAge := max(5*time.Minute, interval)
	if !suppressOnRecentSuccess(cfg, up) {
		return false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.cfg != cfg {
		return false
	}
	rt := s.get(group, up.Name)
	if !up.IsEnabled() || rt == nil || !rt.Enabled || rt.Status != StatusHealthy || !rt.LastProbeOK ||
		rt.LastQualifiedSuccessAt.IsZero() || rt.LastProbeAt.IsZero() {
		return false
	}
	return now.Sub(rt.LastQualifiedSuccessAt) < interval && now.Sub(rt.LastProbeAt) < maxProbeAge
}

func (s *Store) get(group, name string) *upstreamRuntime {
	return s.table.line(group, name)
}

// 以下 Record* 都带 gen（请求发起时那一代的 *Config）。状态表已经换代时
// 直接丢弃这次写入：旧请求的失败不能连坐到同名的新线路，反之亦然。
func (s *Store) RecordSelected(gen *Config, group, name string, backup bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg != gen {
		return
	}
	if rt := s.get(group, name); rt != nil {
		rt.SelectedTotal++
		if backup {
			rt.SelectedAsBackup++
		}
		rt.LastRequestAt = rt.observationTime()
	}
}

func (s *Store) RecordSuccess(gen *Config, group, name string, latency time.Duration) {
	s.recordSuccess(gen, group, name, latency, nil)
}

func (s *Store) recordSuccess(gen *Config, group, name string, latency time.Duration, revision *uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg != gen {
		return
	}
	rt := s.get(group, name)
	if rt == nil || (!rt.Enabled && revision == nil) {
		return
	}
	rt.RequestsOK++
	rt.LastRequestAt = rt.observationTime()
	rt.requestBuckets.record(rt.LastRequestAt, true)
	rt.LastRequestLatency = latency.Milliseconds()
	if !rt.observationIsLive(revision) {
		return
	}
	rt.ConsecutiveFailures = 0

	rt.ConsecutiveSuccesses++
	rt.ProbeFailures = 0
	s.maybeUpLocked(rt, rt.ConsecutiveSuccesses)
	rt.noteSuccess(rt.LastRequestAt, rt.Status == StatusHealthy)
}

func (s *Store) RecordQualifiedSuccess(gen *Config, group, name string) {
	s.recordQualifiedSuccess(gen, group, name, nil)
}

func (s *Store) recordQualifiedSuccess(gen *Config, group, name string, revision *uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg != gen {
		return
	}
	if rt := s.get(group, name); rt != nil && rt.observationIsLive(revision) {
		rt.LastQualifiedSuccessAt = time.Now()
	}
}

func (rt *upstreamRuntime) observationIsLive(revision *uint64) bool {
	return rt.Enabled && (revision == nil || rt.enableRevision == *revision)
}

func (s *Store) RecordFailure(gen *Config, group, name string, errMsg string, latency time.Duration, reasons ...string) {
	s.recordFailure(gen, group, name, errMsg, latency, nil, reasons...)
}

func (s *Store) recordFailure(gen *Config, group, name string, errMsg string, latency time.Duration, revision *uint64, reasons ...string) {
	reason := ""
	if len(reasons) > 0 {
		reason = reasons[0]
	}
	if reason != "" {
		errMsg = certificateErrorSummary(reason)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg != gen {
		return
	}
	rt := s.get(group, name)
	if rt == nil || (!rt.Enabled && revision == nil) {
		return
	}
	rt.RequestsFailed++
	rt.LastRequestAt = rt.observationTime()
	rt.requestBuckets.record(rt.LastRequestAt, false)
	rt.LastRequestLatency = latency.Milliseconds()
	if !rt.observationIsLive(revision) {
		return
	}
	rt.LastRequestError = errMsg
	rt.LastRequestErrorAt = rt.LastRequestAt
	rt.LastRequestReason = reason
	rt.LastRequestErrorCurrent = true
	rt.ConsecutiveSuccesses = 0

	rt.ProbeSuccesses = 0
	rt.ConsecutiveFailures++
	if rt.ConsecutiveFailures >= s.th.FailThreshold {
		s.markDownLocked(rt)
	}
}

// RecordHTTPError 记录“请求拿到了响应，但结果是失败的”（典型是上游 5xx）。
// 只增加失败计数，不影响健康状态：这类错误多半来自 AxonHub 或更深层，不该算到线路上。
func (s *Store) RecordHTTPError(gen *Config, group, name string, latency time.Duration) {
	s.recordHTTPError(gen, group, name, latency, false)
}

func (s *Store) recordHTTPError(gen *Config, group, name string, latency time.Duration, selected bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg != gen {
		return
	}
	rt := s.get(group, name)
	if rt == nil || (!rt.Enabled && !selected) {
		return
	}
	rt.RequestsFailed++
	rt.LastRequestAt = rt.observationTime()
	rt.requestBuckets.record(rt.LastRequestAt, false)
	rt.LastRequestLatency = latency.Milliseconds()
}

// RecordFailover 记录一次“从该线路切到别处”。
func (s *Store) RecordFailover(gen *Config, group, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg != gen {
		return
	}
	if rt := s.get(group, name); rt != nil {
		rt.FailoversOut++
	}
}

// RecordProbe 记录一次主动探针结果。
func (s *Store) RecordProbe(group, name string, ok bool, latency time.Duration, errMsg string) {
	class := "unreachable"
	if ok {
		class = "healthy"
	}
	s.RecordProbeResult(group, name, ProbeResult{OK: ok, Reach: ok, Class: class, LatencyMS: latency.Milliseconds(), Error: errMsg}, false)
}

func (s *Store) RecordProbeResult(group, name string, result ProbeResult, manual bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt := s.get(group, name)
	if rt == nil {
		return
	}
	s.recordProbeLocked(rt, result, manual, rt.Enabled)
}

func (s *Store) recordProbeLocked(rt *upstreamRuntime, result ProbeResult, manual, live bool) {
	at := rt.observationTime()
	s.probeSeq++
	rt.probes.add(s.probeSeq, at, result, manual)
	if !live {
		return // Diagnostic-only samples must not change live health.
	}
	rt.LastProbeOK = result.OK
	rt.Reach, rt.Class, rt.HTTPStatus = result.Reach, result.Class, result.HTTPStatus
	rt.LastProbeAt = at
	rt.LastProbeLatency = result.LatencyMS
	rt.LastProbeReason = result.Reason
	if result.OK {
		rt.LastProbeError = ""
		rt.ProbeFailures = 0
		rt.ProbeSuccesses++
		recovered := s.maybeUpLocked(rt, rt.ProbeSuccesses)
		rt.noteSuccess(rt.LastProbeAt, recovered)
		return
	}
	rt.LastProbeError = redactURLText(result.Error)
	rt.ProbeSuccesses = 0
	rt.ProbeFailures++
	if rt.ProbeFailures >= s.th.FailThreshold {
		s.markDownLocked(rt)
	}
}

func (rt *upstreamRuntime) observationTime() time.Time {
	now := time.Now()
	// A later observation in the same tick must not predate a clamped success.
	if now.Before(rt.LastSuccessAt) {
		return rt.LastSuccessAt
	}
	return now
}

func (rt *upstreamRuntime) noteSuccess(at time.Time, resolvesRequestError bool) {
	if resolvesRequestError {
		rt.LastRequestErrorCurrent = false
	}
	if !rt.LastRequestErrorCurrent {
		// Compare wall times, as clients do after JSON serialization. Coarse
		// clocks can give a recovery the same timestamp as the error it cleared.
		at = at.Round(0)
		if !rt.LastRequestErrorAt.IsZero() && !at.After(rt.LastRequestErrorAt) {
			at = rt.LastRequestErrorAt.Add(time.Nanosecond).Round(0)
		}
		rt.LastSuccessAt = at
	}
	rt.LastObservedSuccessAt = at
}

// maybeUpLocked 用某一个来源的连续成功数判断能否恢复。
// 从未探测过的线路一次成功就够；判死之后要走满恢复阈值。
// 返回值表示是否结束了已降级的故障期，而非首次变为可用。
func (s *Store) maybeUpLocked(rt *upstreamRuntime, successes int) bool {
	if rt.Status == StatusHealthy {
		return false
	}
	need := s.th.RecoverThreshold
	if rt.Status == StatusUnknown || need < 1 {
		need = 1
	}
	if successes < need {
		return false
	}
	recovered := rt.Status == StatusUnhealthy
	rt.Status = StatusHealthy
	rt.UpSince = time.Now()
	rt.DownSince = time.Time{}
	if recovered {
		// Both sources start a fresh failure threshold after recovery.
		rt.ConsecutiveFailures = 0
		rt.ProbeFailures = 0
	}
	return recovered
}

func (s *Store) markDownLocked(rt *upstreamRuntime) {
	if rt.Status != StatusUnhealthy {
		rt.Status = StatusUnhealthy
		rt.DownSince = time.Now()
		rt.UpSince = time.Time{}
		// Successes from before the downgrade cannot count toward recovery.
		rt.ConsecutiveSuccesses = 0
		rt.ProbeSuccesses = 0
	}
}

// Snapshot 返回可用于 JSON 序列化的完整快照。
func (s *Store) Snapshot(cfg *Config) []GroupState {
	return s.snapshot(cfg, false)
}

// Trends are computed only for the status endpoint, not selection, cooldown or /stats.
func (s *Store) snapshot(cfg *Config, includeTrends bool) []GroupState {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var now time.Time
	if includeTrends {
		now = time.Now().UTC()
	}
	out := make([]GroupState, 0, len(cfg.Groups))
	for gi := range cfg.Groups {
		g := &cfg.Groups[gi]
		gs := GroupState{Name: g.Name, Listen: g.Listen, Comment: g.Comment, Protocol: g.Protocol,
			UARules: append([]UARuleConfig{}, g.UARules...), Upstreams: make([]UpstreamState, 0, len(s.table.order[g.Name]))}

		if service := s.table.services[g.Name]; service != nil {
			gs.LastRequestAt = service.LastRequestAt
			if includeTrends {
				gs.RequestBuckets = service.requestBuckets.snapshot(now)
			}
		}
		for _, name := range s.table.order[g.Name] {
			rt := s.table.runtimes[g.Name][name]
			if rt == nil {
				continue
			}
			state := rt.UpstreamState
			if includeTrends {
				window := rt.probes.window(now.Add(-probeWindowDuration))
				state.ProbeWindow = &window
				state.RequestBuckets = rt.requestBuckets.snapshot(now)
			}
			state.EffectivePolicy.FailureStatuses = slices.Clone(state.EffectivePolicy.FailureStatuses)
			gs.Upstreams = append(gs.Upstreams, state)
			if gs.Active == "" && rt.Enabled && rt.Status != StatusUnhealthy {
				gs.Active = rt.Name
			}
		}
		out = append(out, gs)
	}
	return out
}

// Thresholds 返回当前阈值。
func (s *Store) Thresholds() Thresholds {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.th
}
