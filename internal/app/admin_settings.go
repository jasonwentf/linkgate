package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"sort"
)

// Settings exposes the global configuration that the panel can present. A few
// values remain read-only in the structured endpoint (see settingsReadOnly).
type Settings struct {
	Version int            `json:"version"`
	Log     SettingsLog    `json:"log"`
	DataDir string         `json:"data_dir"`
	Admin   SettingsAdmin  `json:"admin"`
	Health  HealthConfig   `json:"health"`
	Retry   RetryConfig    `json:"retry"`
	Buffer  SettingsBuffer `json:"buffer"`
	HTTP    SettingsHTTP   `json:"http"`
}
type SettingsAdmin struct {
	Listen    string `json:"listen"`
	TokenFile string `json:"token_file"`
	Disabled  bool   `json:"disabled"`
}
type SettingsLog struct {
	File         string `json:"file"`
	Format       string `json:"format"`
	MaxSizeBytes int64  `json:"max_size_bytes"`
	MaxBackups   int    `json:"max_backups"`
	RingSize     int    `json:"ring_size"`
	Level        string `json:"level"`
}
type SettingsBuffer struct {
	MaxRequestBytes     int64    `json:"max_request_bytes"`
	SpillThreshold      int64    `json:"spill_threshold"`
	MaxConcurrent       int      `json:"max_concurrent"`
	GlobalMaxConcurrent int      `json:"global_max_concurrent"`
	TempDir             string   `json:"temp_dir"`
	ReadIdleTimeout     Duration `json:"read_idle_timeout"`
}

type SettingsHTTP HTTPConfig

var settingsSchema = buildSchema(reflect.TypeOf(Settings{}))
var uiSchema = buildSchema(reflect.TypeOf(UIConfig{}))

func settingsOf(cfg *Config) Settings {
	return Settings{
		Version: cfg.Version,
		Log: SettingsLog{
			RingSize: cfg.Log.RingSize, Level: cfg.Log.Level, File: cfg.Log.File,
			Format: cfg.Log.Format, MaxSizeBytes: cfg.Log.MaxSizeBytes, MaxBackups: cfg.Log.MaxBackups,
		},
		DataDir: cfg.DataDir,
		Admin:   SettingsAdmin{Listen: cfg.Admin.Listen, TokenFile: cfg.Admin.TokenFile, Disabled: cfg.Admin.Disabled},
		Health:  cfg.Health,
		Retry:   cfg.Retry,
		Buffer:  SettingsBuffer(cfg.Buffer),
		HTTP:    SettingsHTTP(cfg.HTTP),
	}
}

func settingsReadOnly(path string) bool {
	switch path {
	case "version", "admin.disabled", "buffer.temp_dir":
		return true
	}
	return false
}

// Newly exposed writes require a baseline. Old clients retain the optional
// If-Match contract for the fields that were writable before.
func settingsRequireRevision(path string) bool {
	switch path {
	case "buffer.max_request_bytes", "buffer.spill_threshold", "buffer.global_max_concurrent", "buffer.read_idle_timeout", "http.max_idle_conns_per_host", "http.disable_compression":
		return true
	}
	return false
}

func walkPatchFields(fields map[string]json.RawMessage, prefix string, visit func(string, []byte) error) error {
	for key, raw := range fields {
		path := joinFieldPath(prefix, key)
		value := bytes.TrimSpace(raw)
		if err := visit(path, value); err != nil {
			return err
		}
		if len(value) > 0 && value[0] == '{' {
			obj, err := decodeObjectStrict(value)
			if err != nil {
				return err
			}
			if err := walkPatchFields(obj, path, visit); err != nil {
				return err
			}
		}
	}
	return nil
}

func rejectNullValue(value []byte) error {
	if bytes.Equal(value, []byte("null")) {
		return &APIError{400, "设置不接受 null；请填写明确的值"}
	}
	return nil
}

func rejectNull(fields map[string]json.RawMessage) error {
	return walkPatchFields(fields, "", func(_ string, value []byte) error { return rejectNullValue(value) })
}

func checkSettingsPatch(fields map[string]json.RawMessage) (bool, error) {
	requireRevision := false
	err := walkPatchFields(fields, "", func(path string, value []byte) error {
		if settingsReadOnly(path) {
			return &APIError{400, path + " 为只读设置；不可通过此接口修改"}
		}
		if settingsRequireRevision(path) {
			requireRevision = true
		}
		if path == "health.probe.suppress_on_recent_success" && bytes.Equal(value, []byte("null")) {
			requireRevision = true
			return nil
		}
		return rejectNullValue(value)
	})
	return requireRevision, err
}

// Settings objects patch recursively; arrays/scalars replace. Null is allowed
// only for the explicitly inheritable probe flag checked by checkSettingsPatch.
func mergePatch(old any, fields map[string]json.RawMessage, dst any) error {
	b, err := json.Marshal(old)
	if err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	for k, v := range fields {
		if trimmed := bytes.TrimSpace(v); len(trimmed) > 0 && trimmed[0] == '{' {
			var prior map[string]json.RawMessage
			if err := json.Unmarshal(all[k], &prior); err != nil {
				return err
			}
			patch, err := decodeObjectStrict(v)
			if err != nil {
				return err
			}
			var merged map[string]json.RawMessage
			if err := mergePatch(prior, patch, &merged); err != nil {
				return err
			}
			v, err = json.Marshal(merged)
			if err != nil {
				return err
			}
		}
		all[k] = v
	}
	b, err = json.Marshal(all)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

type SettingField struct {
	Path     string `json:"path"`
	Effect   string `json:"effect"`
	ReadOnly bool   `json:"read_only,omitempty"`
}

func settingFields(node *schemaNode, prefix string) []SettingField {
	var out []SettingField
	for k, child := range node.fields {
		path := joinFieldPath(prefix, k)
		if child != nil && len(child.fields) > 0 {
			out = append(out, settingFields(child, path)...)
		} else {
			effect := "hot"
			if path == "health.interval" || path == "health.suppress_on_recent_success" {
				effect = "next_cycle"
			}
			switch path {
			case "log.file", "log.format", "log.max_size_bytes", "log.max_backups", "data_dir", "admin.listen", "admin.token_file":
				effect = "restart"
			}
			out = append(out, SettingField{Path: path, Effect: effect, ReadOnly: settingsReadOnly(path)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (a *AdminServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.gate.RLock()
		defer a.gate.RUnlock()
		a.mu.RLock()
		cfg := a.cfg
		saved := a.saved
		revision := a.configRevision
		pending := append([]string{}, a.pendingRestart...)
		a.mu.RUnlock()
		w.Header().Set("Cache-Control", "no-store")
		if revision != "" {
			w.Header().Set("ETag", revision)
		}
		restart := map[string]any{"log.file": cfg.Log.File, "log.format": cfg.Log.Format, "log.max_size_bytes": cfg.Log.MaxSizeBytes, "log.max_backups": cfg.Log.MaxBackups, "data_dir": cfg.DataDir, "admin.listen": cfg.Admin.Listen, "admin.token_file": cfg.Admin.TokenFile}
		fields := settingFields(settingsSchema, "")
		writeJSON(w, 200, map[string]any{"settings": settingsOf(saved), "active_settings": settingsOf(cfg), "fields": fields, "restart_required": restart, "pending_restart": pending, "revision": revision})
	case http.MethodPut:
		var input Settings
		var result settingsCommitResult
		fields, err := decodeFields(r, settingsSchema, &input)
		requireRevision := false
		if err == nil {
			requireRevision, err = checkSettingsPatch(fields)
		}
		if err == nil {
			var revision string
			revision, err = configIfMatch(r, requireRevision)
			if err != nil {
				a.mutationResult(w, r.Method, err)
				return
			}
			result, err = a.manager.mutateSettingsWithResult(revision, func(cfg *Config) error {
				var next Settings
				if err := mergePatch(settingsOf(cfg), fields, &next); err != nil {
					return err
				}
				if next.Log.RingSize < 1 || next.Log.RingSize > 100000 || next.Buffer.MaxConcurrent < 1 || next.Retry.MaxAttempts < 1 || next.Health.FailThreshold < 1 || next.Health.RecoverThreshold < 1 {
					return &APIError{400, "容量、并发数、尝试次数与健康阈值必须大于 0；ring_size 上限 100000"}
				}
				if next.Buffer.MaxRequestBytes <= 0 || next.Buffer.SpillThreshold <= 0 || next.Buffer.GlobalMaxConcurrent <= 0 {
					return &APIError{400, "buffer.max_request_bytes、spill_threshold、global_max_concurrent 必须大于 0"}
				}
				if next.HTTP.MaxIdleConnsPerHost < 0 {
					return &APIError{400, "http.max_idle_conns_per_host 不能为负"}
				}
				cfg.Log.File, cfg.Log.Format, cfg.Log.MaxSizeBytes, cfg.Log.MaxBackups = next.Log.File, next.Log.Format, next.Log.MaxSizeBytes, next.Log.MaxBackups
				cfg.DataDir = next.DataDir
				cfg.Admin.Listen, cfg.Admin.TokenFile = next.Admin.Listen, next.Admin.TokenFile
				cfg.Log.RingSize, cfg.Log.Level = next.Log.RingSize, next.Log.Level
				cfg.Buffer = BufferConfig(next.Buffer)
				cfg.Health, cfg.Retry = next.Health, next.Retry
				cfg.HTTP = HTTPConfig(next.HTTP)
				return nil
			})
		}
		if err != nil {
			a.mutationResult(w, r.Method, err)
			return
		}
		message := "已保存并热生效"
		if len(result.pendingRestart) > 0 {
			message = "已保存；启动资源将在重启后生效"
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, map[string]any{"ok": true, "pending_restart": result.pendingRestart, "message": message, "revision": result.revision})
	default:
		writeJSON(w, 405, map[string]any{"error": "只支持 GET/PUT"})
	}
}

func (a *AdminServer) handleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, 405, map[string]any{"error": "只支持 GET"})
		return
	}
	a.gate.RLock()
	defer a.gate.RUnlock()
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	groups := a.store.Snapshot(cfg)
	sortServiceStates(groups, cfg.UI)
	lines := 0
	for _, g := range groups {
		lines += len(g.Upstreams)
	}
	retained, total := a.events.Counts()
	writeJSON(w, 200, map[string]any{"service_count": len(groups), "line_count": lines, "event_count": retained, "event_total": total, "groups": a.store.ServiceStats(groups), "ui": cfg.UI, "counter_scope": "process_lifetime", "event_rings": a.events.RingStats(), "storage": map[string]any{"spill_threshold": cfg.Buffer.SpillThreshold, "max_request_bytes": cfg.Buffer.MaxRequestBytes, "log_file_configured": cfg.Log.File != "", "global_max_concurrent": cfg.Buffer.GlobalMaxConcurrent}})
}

func (a *AdminServer) handleUIOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeJSON(w, 405, map[string]any{"error": "只支持 PUT"})
		return
	}
	revision, err := configIfMatch(r, true)
	if err != nil {
		a.mutationResult(w, r.Method, err)
		return
	}
	var input UIConfig
	fields, err := decodeFields(r, uiSchema, &input)
	if err == nil {
		err = rejectNull(fields)
	}
	if err == nil {
		err = a.manager.mutateAtRevision(revision, func(cfg *Config) error {
			if _, ok := fields["service_order"]; ok {
				if len(input.ServiceOrder) != len(cfg.Groups) {
					return &APIError{400, "service_order 必须包含全部现有服务，且每个名称只出现一次"}
				}
			}
			if err := mergeFields(cfg.UI, fields, &cfg.UI); err != nil {
				return err
			}
			if _, ok := fields["service_order"]; ok {
				seen := make(map[string]bool)
				ordered := make([]GroupConfig, 0, len(cfg.Groups))
				for _, name := range cfg.UI.ServiceOrder {
					g := cfg.Group(name)
					if g == nil || seen[name] {
						return &APIError{400, "service_order 含未知或重复服务"}
					}
					seen[name] = true
					ordered = append(ordered, *g)
				}
				cfg.Groups = ordered
			}
			return nil
		})
	}
	a.mutationResult(w, r.Method, err)
}

type upstreamOrder struct {
	Order []string `json:"order"`
}

var orderSchema = buildSchema(reflect.TypeOf(upstreamOrder{}))

func (a *AdminServer) handleUpstreamOrder(w http.ResponseWriter, r *http.Request, group string) {
	if r.Method != http.MethodPut {
		writeJSON(w, 405, map[string]any{"error": "只支持 PUT"})
		return
	}
	var input upstreamOrder
	fields, err := decodeFields(r, orderSchema, &input)
	if err == nil {
		err = rejectNull(fields)
	}
	if err == nil {
		var revision string
		revision, err = configIfMatch(r, false)
		if err != nil {
			a.mutationResult(w, r.Method, err)
			return
		}
		err = a.manager.mutateAtRevision(revision, func(cfg *Config) error {
			g := cfg.Group(group)
			if g == nil {
				return &APIError{404, "未知服务"}
			}
			if _, ok := fields["order"]; !ok || len(input.Order) != len(g.Upstreams) {
				return &APIError{400, "order 必须包含全部线路"}
			}
			seen := make(map[string]bool)
			ordered := make([]UpstreamConfig, 0, len(input.Order))
			for i, name := range input.Order {
				u := findUpstream(g, name)
				if u == nil || seen[name] {
					return &APIError{400, "order 含未知或重复线路"}
				}
				seen[name] = true
				copy := *u
				priority := (i + 1) * 10
				copy.Priority = &priority
				ordered = append(ordered, copy)
			}
			g.Upstreams = ordered
			return nil
		})
	}
	a.mutationResult(w, r.Method, err)
}
