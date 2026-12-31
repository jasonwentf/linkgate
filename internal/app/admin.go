package app

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"linkgate/internal/ui"
)

// AdminServer 提供本机管理接口与面板。
//
// 安全边界：只应监听回环地址；所有 /v1 接口都要求 X-Linkgate-Token，
// 写接口额外校验 Origin，避免浏览器里的恶意页面越权改配置。
type AdminServer struct {
	mu             sync.RWMutex
	cfg            *Config
	saved          *Config
	pendingRestart []string
	configRevision string
	engine         *Engine
	store          *Store
	events         *EventLog
	manager        *ConfigManager
	gate           *sync.RWMutex
	cfgPath        string
	log            *slog.Logger
	token          string
	startedAt      time.Time
	version        string
	prober         Prober
	updater        *updateService
	updateDownload *updateDownloadService
}

// Prober 是即时探测能力（由 HealthMonitor 实现）。
type Prober interface {
	ProbeNowResult(group, name string) ProbeResult
}

func NewAdminServer(cfg *Config, engine *Engine, store *Store, events *EventLog,
	cfgPath string, logger *slog.Logger) *AdminServer {
	a := &AdminServer{
		cfg:       cfg,
		saved:     cfg,
		engine:    engine,
		store:     store,
		events:    events,
		gate:      &sync.RWMutex{},
		cfgPath:   cfgPath,
		log:       logger,
		startedAt: time.Now().Round(0),
		version:   Version,
	}
	a.token = loadOrCreateToken(cfg)
	return a
}

// SetVersion 让 main 把构建版本传给面板。
func (a *AdminServer) SetVersion(v string) {
	a.mu.Lock()
	if a.version != v {
		a.version = v
		a.updater = nil
	}
	a.mu.Unlock()
}

// Token 返回管理令牌（托盘程序读取）。
func (a *AdminServer) Token() string { return a.token }

func loadOrCreateToken(cfg *Config) string {
	path := cfg.Admin.TokenFile
	if path == "" {
		path = filepath.Join(ExpandPath(cfg.DataDir), "admin.token")
	}
	path = ExpandPath(path)
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 16 {
			return s
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	tok := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err == nil {
		_ = os.WriteFile(path, []byte(tok+"\n"), 0o600)
	}
	return tok
}

func (a *AdminServer) Update(cfg *Config) {
	a.mu.Lock()
	a.cfg = cfg
	a.mu.Unlock()
}

func (a *AdminServer) updateSaved(saved *Config, pending []string, revision string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.saved = saved
	a.pendingRestart = append([]string{}, pending...)
	a.configRevision = revision
}

func (a *AdminServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/__linkgate/v1/health", a.handleHealth)
	mux.HandleFunc("/__linkgate/v1/status", a.auth(a.handleStatus))
	mux.HandleFunc("/__linkgate/v1/update/download", a.auth(a.handleUpdateDownload))
	mux.HandleFunc("/__linkgate/v1/update/check", a.auth(a.handleUpdate(http.MethodPost)))
	mux.HandleFunc("/__linkgate/v1/update/status", a.auth(a.handleUpdate(http.MethodGet)))
	mux.HandleFunc("/__linkgate/v1/events", a.auth(a.handleEvents))
	mux.HandleFunc("/__linkgate/v1/settings", a.auth(a.handleSettings))
	mux.HandleFunc("/__linkgate/v1/stats", a.auth(a.handleStats))
	mux.HandleFunc("/__linkgate/v1/ui/order", a.auth(a.handleUIOrder))
	mux.HandleFunc("/__linkgate/v1/config", a.auth(a.handleConfig))
	mux.HandleFunc("/__linkgate/v1/config/preview", a.auth(a.handleConfigPreview))
	for _, action := range []string{"export", "preview", "apply"} {
		mux.HandleFunc("/__linkgate/v1/transfer/"+action, a.auth(a.handleTransfer(action)))
	}
	mux.HandleFunc("/__linkgate/v1/groups", a.auth(a.handleGroups))
	mux.HandleFunc("/__linkgate/v1/groups/", a.auth(a.handleGroupUpstreams))
	mux.HandleFunc("/__linkgate/v1/probe", a.auth(a.handleProbe))
	mux.HandleFunc("/__linkgate/v1/probes", a.auth(a.handleProbes))
	mux.HandleFunc("/__linkgate/v1/toggle", a.auth(a.handleToggle))
	mux.HandleFunc("/__linkgate/v1/reload", a.auth(a.handleReload))
	mux.HandleFunc("/__linkgate/ui", a.handleUI)
	mux.HandleFunc("/", a.handleUI)
	return mux
}

func (a *AdminServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Linkgate-Token") != a.token && !a.cookieOK(r) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "缺少或错误的 X-Linkgate-Token"})
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("Origin") != "" {
			if !originMatchesHost(r.Header.Get("Origin"), r.Host) {
				writeJSON(w, http.StatusForbidden, map[string]any{"error": "Origin 不被允许"})
				return
			}
		}
		next(w, r)
	}
}

// cookieName binds the browser token to the active management port. It is not a
// security boundary; loopback access remains shared by local users.
func (a *AdminServer) cookieName() string {
	a.mu.RLock()
	listen := a.cfg.Admin.Listen
	a.mu.RUnlock()
	_, port, err := net.SplitHostPort(listen)
	if err != nil || port == "" {
		return "linkgate_token"
	}
	return "linkgate_token_" + port
}

func (a *AdminServer) cookieOK(r *http.Request) bool {
	if !isLoopback(r.RemoteAddr) {
		return false
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "none" && site != "same-origin" {
		return false
	}
	if c, err := r.Cookie(a.cookieName()); err == nil {
		return c.Value == a.token
	}
	// Accept the pre-port-scoped cookie for one compatibility cycle. A present
	// instance cookie always takes precedence, even when its value is stale.
	c, err := r.Cookie("linkgate_token")
	return err == nil && c.Value == a.token
}

func isLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// originMatchesHost 按请求实际的 Host 判断同源，而不是按配置里的监听地址。
// 监听地址写成 :8766 时，用局域网 IP 打开面板也必须能用。
func originMatchesHost(origin, host string) bool {
	if origin == "" || host == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	if strings.EqualFold(u.Host, host) {
		return true
	}
	oh, _, err1 := splitHostPort(u.Host)
	hh, _, err2 := splitHostPort(host)
	if err1 != nil || err2 != nil {
		return false
	}
	return isLoopbackHost(oh) && isLoopbackHost(hh)
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "[::1]"
}

func splitHostPort(addr string) (string, string, error) {
	i := strings.LastIndex(addr, ":")
	if i <= 0 {
		return "", "", fmt.Errorf("bad addr %q", addr)
	}
	return addr[:i], addr[i+1:], nil
}

func (a *AdminServer) handleHealth(w http.ResponseWriter, r *http.Request) {
	a.mu.RLock()
	ver := a.version
	a.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"version": ver,
		"uptime":  a.uptimeSeconds(),
	})
}

func (a *AdminServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 GET"})
		return
	}
	a.gate.RLock()
	defer a.gate.RUnlock()
	a.mu.RLock()
	cfg := a.cfg
	ver := a.version
	revision := a.configRevision
	pending := append([]string{}, a.pendingRestart...)
	a.mu.RUnlock()

	type status struct {
		Version        string         `json:"version"`
		Revision       string         `json:"revision,omitempty"`
		StartedAt      time.Time      `json:"started_at"`
		UptimeSec      int64          `json:"uptime_seconds"`
		Config         string         `json:"config_path"`
		Groups         []GroupState   `json:"groups"`
		LastSeq        uint64         `json:"last_seq"`
		UI             UIConfig       `json:"ui"`
		PendingRestart []string       `json:"pending_restart"`
		Inflight       inflightStatus `json:"inflight"`
	}
	groups := a.store.snapshot(cfg, true)
	sortServiceStates(groups, cfg.UI)
	inflight := inflightStatus{PerGroup: map[string]int{}, GlobalLimit: cfg.Buffer.GlobalMaxConcurrent, PerGroupLimit: cfg.Buffer.MaxConcurrent}
	if a.engine != nil {
		inflight = a.engine.inflightSnapshot()
	}
	writeJSON(w, http.StatusOK, status{
		Version:        ver,
		Revision:       revision,
		StartedAt:      a.startedAt,
		UptimeSec:      a.uptimeSeconds(),
		Config:         a.cfgPath,
		Groups:         groups,
		UI:             cfg.UI,
		PendingRestart: pending,
		LastSeq:        a.events.LastSeq(),
		Inflight:       inflight,
	})
}

func (a *AdminServer) handleUpdate(method string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		if a.cfg.Admin.Disabled {
			a.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		if r.Method != method {
			a.mu.Unlock()
			w.Header().Set("Allow", method)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 " + method})
			return
		}
		if a.updater == nil {
			a.updater = newUpdateService(a.version, a.events)
		}
		updater := a.updater
		download, dataDir := a.updateDownload, a.cfg.DataDir
		a.mu.Unlock()

		if method == http.MethodGet {
			status := updater.snapshot()
			status.Download, status.Transaction = updateProgressSnapshot(dataDir, download)
			writeJSON(w, http.StatusOK, status)
			return
		}
		status := updater.start()
		if status.State == "checking" {
			w.Header().Set("Retry-After", "1")
			writeJSON(w, http.StatusAccepted, status)
			return
		}
		writeJSON(w, http.StatusOK, status)
	}
}

func (a *AdminServer) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "只支持 GET"})
		return
	}
	after := parseUint(r.URL.Query().Get("after"))
	limit := int(parseUint(r.URL.Query().Get("limit")))
	stream := r.URL.Query().Get("stream")
	if stream != "" && stream != "state" && stream != "request" {
		writeJSON(w, 400, map[string]any{"error": "stream 只支持 state/request"})
		return
	}
	evs, last := a.events.QueryStream(r.URL.Query().Get("group"), stream, r.URL.Query().Get("kind"), after, limit)
	writeJSON(w, http.StatusOK, map[string]any{"events": evs, "last_seq": last})
}

func (a *AdminServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	if a.manager == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "配置管理器未就绪"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		snapshot := a.manager.snapshot()
		w.Header().Set("ETag", snapshot.Revision)
		writeJSON(w, http.StatusOK, snapshot)
	case http.MethodPut, http.MethodPost:
		revision, err := configIfMatch(r, true)
		if err == nil {
			var body []byte
			body, err = readWholeConfigBody(r)
			if err == nil {
				err = a.manager.saveAtRevision(body, revision)
			}
		}
		if err != nil {
			writeJSON(w, apiErrorStatus(err), map[string]any{"error": redactURLText(err.Error())})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 GET/PUT/POST"})
	}
}

func (a *AdminServer) uptimeSeconds() int64 {
	n := int64(time.Now().Round(0).Sub(a.startedAt).Seconds())
	if n < 0 {
		return 0
	}
	return n
}

func (a *AdminServer) handleProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	group := r.URL.Query().Get("group")
	name := r.URL.Query().Get("upstream")
	a.mu.RLock()
	p := a.prober
	a.mu.RUnlock()
	if p == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "探针未就绪"})
		return
	}
	a.gate.RLock()
	exists := a.exists(group, name)
	a.gate.RUnlock()
	if !exists {
		writeJSON(w, 404, map[string]any{"error": "没有这条线路"})
		return
	}
	result := p.ProbeNowResult(group, name)
	result.Error = redactURLText(result.Error)
	level, summary := "info", "成功"
	if !result.OK {
		level, summary = "warn", "失败"
	}
	message := fmt.Sprintf("手动探测%s（%s，class=%s，reason=%s，HTTP %d，%d ms）", summary, group+"/"+name, result.Class, result.Reason, result.HTTPStatus, result.LatencyMS)
	if result.Error != "" {
		message += "：" + result.Error
	}
	a.events.Add(Event{Level: level, Kind: "probe", Group: group, Upstream: name,
		Status: result.HTTPStatus, DurationMS: result.LatencyMS, Message: message})
	writeJSON(w, http.StatusOK, result)
}

func (a *AdminServer) handleProbes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 GET"})
		return
	}
	q := r.URL.Query()
	group, name := q.Get("group"), q.Get("upstream")
	if group == "" || name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "必须指定 group 和 upstream"})
		return
	}
	var since time.Time
	switch q.Get("window") {
	case "", "1h":
		since = time.Now().Add(-probeWindowDuration)
	case "15m":
		since = time.Now().Add(-15 * time.Minute)
	case "run":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "window 只支持 15m/1h/run"})
		return
	}
	limit := probeHistoryCapacity
	if q.Has("limit") {
		n, err := strconv.ParseUint(q.Get("limit"), 10, 64)
		if err != nil || n == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "limit 必须为正整数"})
			return
		}
		limit = int(min(n, probeHistoryCapacity))
	}
	var after *uint64
	if q.Has("after") {
		seq, err := strconv.ParseUint(q.Get("after"), 10, 64)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "after 必须为非负整数"})
			return
		}
		after = &seq
	}
	a.gate.RLock()
	page, ok := a.store.queryProbes(group, name, since, after, limit)
	a.gate.RUnlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "没有这条线路"})
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (a *AdminServer) handleToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	revision, err := configIfMatch(r, false)
	if err != nil {
		writeJSON(w, apiErrorStatus(err), map[string]any{"error": err.Error()})
		return
	}
	group := r.URL.Query().Get("group")
	name := r.URL.Query().Get("upstream")
	enabled := r.URL.Query().Get("enabled") != "false"
	result, err := a.toggleAtRevision(revision, group, name, enabled)
	if err != nil {
		writeJSON(w, apiErrorStatus(err), map[string]any{"error": err.Error()})
		return
	}
	switch result {
	case toggleMissing:
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "没有这条线路：" + group + "/" + name})
	case toggleConfiguredDisabled:
		writeJSON(w, http.StatusConflict, map[string]any{
			"code": "configured_disabled", "error": "线路已在配置中禁用，请编辑线路并保存以启用"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "enabled": enabled})
	}
}

// SetProber 注册探针实现。
func (a *AdminServer) SetProber(p Prober) {
	a.mu.Lock()
	a.prober = p
	a.mu.Unlock()
}

func (a *AdminServer) exists(group, name string) bool {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	g := cfg.Group(group)
	if g == nil {
		return false
	}
	return findUpstream(g, name) != nil
}

// handleReload 只重新读取配置文件并应用，不写盘，也不产生 .bak。
// 托盘上的「重新加载配置」走这个接口。
func (a *AdminServer) handleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	if err := a.manager.Reload(); err != nil {
		writeJSON(w, apiErrorStatus(err), map[string]any{"error": redactURLText(err.Error())})
		return
	}
	a.events.Add(Event{Level: "info", Kind: "config", Message: "重新读取配置文件并应用"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *AdminServer) handleUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/__linkgate/ui" && r.URL.Path != "/__linkgate/ui/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if isLoopback(r.RemoteAddr) {
		switch r.Header.Get("Sec-Fetch-Site") {
		case "", "none":
			http.SetCookie(w, &http.Cookie{
				Name:     a.cookieName(),
				Value:    a.token,
				Path:     "/__linkgate/",
				HttpOnly: true,
				SameSite: http.SameSiteStrictMode,
			})
		}
	}
	b, err := ui.IndexHTML()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func parseUint(s string) uint64 {
	var v uint64
	for _, c := range s {
		if c < '0' || c > '9' {
			return v
		}
		v = v*10 + uint64(c-'0')
	}
	return v
}
