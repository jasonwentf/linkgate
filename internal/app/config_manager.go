package app

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
)

// ConfigManager is the single serialized writer for YAML, CRUD and reloads.
// Only preparation and disk I/O can fail. Publication under gate is infallible.
type ConfigManager struct {
	mu          sync.Mutex
	gate        *sync.RWMutex
	closed      bool
	path        string
	raw         []byte
	instance    string
	transferKey string // separate from the public configuration revision
	generation  uint64
	cfg         *Config // live generation
	saved       *Config // last accepted disk configuration, including pending restart
	engine      *Engine
	store       *Store
	monitor     *HealthMonitor
	admin       *AdminServer
	listeners   *ListenerManager
	events      *EventLog
}

// errManagerClosed 表示配置管理器已经进入关闭流程，拒绝新的写事务。
func errManagerClosed() error {
	return &APIError{503, "服务正在关闭，配置写操作被拒绝"}
}

func NewConfigManager(path string, cfg *Config, engine *Engine, store *Store, monitor *HealthMonitor, events *EventLog, log *slog.Logger) (*ConfigManager, error) {
	path, err := filepath.Abs(ExpandPath(path))
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// Load captures the exact bytes used to build the runtime; do not bind a
	// later disk edit to that runtime as its accepted YAML.
	if cfg.loadedYAML != nil && !bytes.Equal(raw, cfg.loadedYAML) {
		return nil, errors.New("启动期间磁盘配置已变更，未接受新配置")
	}
	m := &ConfigManager{path: path, raw: raw, instance: rand.Text(), transferKey: rand.Text(), generation: 1, cfg: cfg, saved: cfg, engine: engine, store: store, monitor: monitor,
		events: events, gate: engine.gate, listeners: NewListenerManager(log)}
	return m, nil
}

func (m *ConfigManager) SetAdmin(a *AdminServer) {
	m.admin = a
	a.manager = m
	a.gate = m.gate
	m.monitor.gate = m.gate
	a.updateSaved(m.saved, restartFields(m.cfg, m.saved), m.revision())
}
func (m *ConfigManager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errManagerClosed()
	}
	plan, err := m.listeners.Prepare(m.specs(m.cfg, m.engine.snapshotGroups()))
	if err != nil {
		return err
	}
	plan.Commit()
	return nil
}

// Close 与所有写事务共用 m.mu：先置 closed 再清监听，保证不会出现
// “Prepare 已拿到复用监听、Close 却先清空 active、Commit 再拿到 nil 监听”的竞态；
// closed 之后到达的写事务直接拒绝，避免排队请求把监听重新打开。
func (m *ConfigManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.mu.Unlock()
	m.listeners.Close()
}

// specs 为某一代配置装配监听器。组处理器直接绑定到该代已建好的 groupRuntime，
// 不在请求时按组名回查 engine，避免换组名/互换监听地址时旧 dispatch 读到新映射。
func (m *ConfigManager) specs(cfg *Config, groups map[string]*groupRuntime) []ListenerSpec {
	out := make([]ListenerSpec, 0, len(cfg.Groups)+1)
	for _, g := range cfg.Groups {
		out = append(out, ListenerSpec{g.Name, g.Listen, NewHTTPListener(m.engine.handlerFor(groups[g.Name]), false, m.gate)})
	}
	if !cfg.Admin.Disabled {
		out = append(out, ListenerSpec{"admin", cfg.Admin.Listen, NewHTTPListener(m.admin.Handler(), true, m.gate)})
	}
	return out
}

// Save is the in-process replacement entry point. HTTP callers must use
// saveAtRevision so a draft cannot overwrite a newer accepted configuration.
func (m *ConfigManager) Save(raw []byte) error { return m.saveAtRevision(raw, "") }

func (m *ConfigManager) saveAtRevision(raw []byte, revision string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkWrite(revision); err != nil {
		return err
	}
	next, err := Parse(raw)
	if err != nil {
		return &APIError{validationStatus(err), err.Error()}
	}
	return m.commit(raw, next, true)
}

// Mutate clones the last accepted config while holding the writer lock, preventing lost updates.
// Starting from saved values preserves any staged restart fields during unrelated CRUD.
func (m *ConfigManager) Mutate(change func(*Config) error) error {
	return m.mutateAtRevision("", change)
}

func (m *ConfigManager) mutateAtRevision(revision string, change func(*Config) error) error {
	return m.mutate(revision, change, m.commit)
}

// mutateSettings explicitly allows staging startup-only fields. Live resources
// remain unchanged until a process restart; all hot fields still commit atomically.
func (m *ConfigManager) mutateSettings(revision string, change func(*Config) error) error {
	return m.mutate(revision, change, m.commitStaged)
}

type settingsCommitResult struct {
	revision       string
	pendingRestart []string
}

func (m *ConfigManager) mutateSettingsWithResult(revision string, change func(*Config) error) (settingsCommitResult, error) {
	var result settingsCommitResult
	err := m.mutate(revision, change, func(raw []byte, next *Config, save bool) error {
		if err := m.commitStaged(raw, next, save); err != nil {
			return err
		}
		// mutate still holds the writer lock, so this is this commit's result.
		result = settingsCommitResult{m.revision(), restartFields(m.cfg, m.saved)}
		return nil
	})
	return result, err
}

func (m *ConfigManager) checkWrite(revision string) error {
	if m.closed {
		return errManagerClosed()
	}
	if err := m.checkRevision(revision); err != nil {
		return err
	}
	return checkConfigFile(m.path, m.raw)
}

func (m *ConfigManager) mutate(revision string, change func(*Config) error, commit func([]byte, *Config, bool) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkWrite(revision); err != nil {
		return err
	}
	raw, err := m.saved.Marshal()
	if err != nil {
		return err
	}
	// The accepted generation already holds its trust roots. Validate only the
	// candidate after the patch, which may replace a now-unreadable CA path.
	next, err := decodeConfig(raw)
	if err != nil {
		return err
	}
	if err := change(next); err != nil {
		return err
	}
	next.applyDefaults()
	if err := next.Validate(); err != nil {
		return &APIError{validationStatus(err), err.Error()}
	}
	raw, err = next.Marshal()
	if err != nil {
		return err
	}
	return commit(raw, next, true)
}

func carryRestart(dst, src *Config) {
	dst.DataDir = src.DataDir
	dst.Admin.Listen, dst.Admin.TokenFile = src.Admin.Listen, src.Admin.TokenFile
	dst.Log.File, dst.Log.Format, dst.Log.MaxSizeBytes, dst.Log.MaxBackups = src.Log.File, src.Log.Format, src.Log.MaxSizeBytes, src.Log.MaxBackups
}
func carryPending(dst, src *Config, fields []string) {
	for _, field := range fields {
		switch field {
		case "data_dir":
			dst.DataDir = src.DataDir
		case "admin.listen":
			dst.Admin.Listen = src.Admin.Listen
		case "admin.token_file":
			dst.Admin.TokenFile = src.Admin.TokenFile
		case "log.file":
			dst.Log.File = src.Log.File
		case "log.format":
			dst.Log.Format = src.Log.Format
		case "log.max_size_bytes":
			dst.Log.MaxSizeBytes = src.Log.MaxSizeBytes
		case "log.max_backups":
			dst.Log.MaxBackups = src.Log.MaxBackups
		}
	}
}
func restartFields(live, saved *Config) []string {
	fields := make([]string, 0)
	for _, v := range []struct {
		name string
		a, b any
	}{
		{"data_dir", live.DataDir, saved.DataDir}, {"admin.listen", live.Admin.Listen, saved.Admin.Listen}, {"admin.token_file", live.Admin.TokenFile, saved.Admin.TokenFile}, {"log.file", live.Log.File, saved.Log.File}, {"log.format", live.Log.Format, saved.Log.Format}, {"log.max_size_bytes", live.Log.MaxSizeBytes, saved.Log.MaxSizeBytes}, {"log.max_backups", live.Log.MaxBackups, saved.Log.MaxBackups},
	} {
		if !reflect.DeepEqual(v.a, v.b) {
			fields = append(fields, v.name)
		}
	}
	return fields
}
func (m *ConfigManager) PendingRestart() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return restartFields(m.cfg, m.saved)
}
func (m *ConfigManager) SavedConfig() *Config { m.mu.Lock(); defer m.mu.Unlock(); return m.saved }
func (m *ConfigManager) commitStaged(raw []byte, saved *Config, save bool) error {
	live := *saved
	carryRestart(&live, m.cfg)
	return m.publish(raw, &live, saved, save)
}

// Reload accepts an externally edited file, or restores the last accepted bytes on failure.
// No .bak is created on successful reload (the legacy contract).
func (m *ConfigManager) Reload() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errManagerClosed()
	}
	raw, err := os.ReadFile(m.path)
	if err != nil {
		return err
	}
	next, err := Parse(raw)
	if err != nil {
		err = &APIError{validationStatus(err), err.Error()}
	}
	if err == nil {
		err = m.commit(raw, next, false)
	}
	if err == nil {
		return nil
	}
	var stale *APIError
	if !bytes.Equal(raw, m.raw) && !(errors.As(err, &stale) && stale.Status == http.StatusPreconditionFailed) {
		// Check the failed draft again immediately before replacing it. A newer
		// external edit must survive even when this reload could not apply.
		if restoreErr := restoreConfigFile(m.path, m.raw, raw); restoreErr != nil {
			return fmt.Errorf("重载失败，运行态未变: %v；未恢复磁盘配置: %w", err, restoreErr)
		}
	}
	return err
}

// commit receives a validated candidate with its CA bundle snapshot already loaded.
func (m *ConfigManager) commit(raw []byte, next *Config, save bool) error {
	live, err := wholeConfigLive(m.cfg, m.saved, next)
	if err != nil {
		return err
	}
	return m.publish(raw, live, next, save)
}

// wholeConfigLive is shared by preview and commit. No paths are opened here.
func wholeConfigLive(current, accepted, next *Config) (*Config, error) {
	// Once startup resources are staged, compare them field-by-field to live
	// values. YAML edits may update/cancel individual pending fields, but none
	// of these resources may take the legacy hot-apply path as a side effect.
	if len(restartFields(current, accepted)) > 0 {
		live := *next
		carryPending(&live, current, restartFields(current, next))
		return &live, nil
	}
	// These resources are initialized before serving; do not silently accept ineffective edits.
	oldLog, nextLog := current.Log, next.Log
	oldLog.RingSize, nextLog.RingSize = 0, 0
	oldLog.Level, nextLog.Level = "", ""
	if !reflect.DeepEqual(oldLog, nextLog) || next.DataDir != current.DataDir || next.Admin.TokenFile != current.Admin.TokenFile {
		return nil, &APIError{409, "log 文件/格式/轮转参数、data_dir、admin.token_file 的变更需要重启；本次未应用"}
	}
	return next, nil
}

func (m *ConfigManager) publish(raw []byte, next, saved *Config, save bool) error {
	return m.publishWithOptions(raw, next, saved, save, true, nil)
}

func (m *ConfigManager) publishWithOptions(raw []byte, next, saved *Config, save, verboseListenerErrors bool, precommit func() error) error {
	if next != saved {
		// Restart fields may affect validation (e.g. a live listen address can
		// conflict with a new group). Both configs use the same CA snapshot.
		if err := next.validate(false); err != nil {
			return &APIError{validationStatus(err), err.Error()}
		}
	}
	groups, err := buildGroups(next)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			closeGroupTransports(groups)
		}
	}()
	plan, err := m.listeners.prepare(m.specs(next, groups), verboseListenerErrors)
	if err != nil {
		if verboseListenerErrors {
			m.events.Add(Event{Level: "warn", Kind: "config", Message: "监听预检失败，配置未变: " + err.Error()})
		}
		return err
	}
	defer plan.Abort()

	m.gate.Lock()
	defer m.gate.Unlock()
	if precommit != nil {
		if err := precommit(); err != nil {
			return err
		}
	}
	if save {
		if err := saveConfigFile(m.path, raw, m.raw); err != nil {
			return fmt.Errorf("保存配置失败（运行态未变）: %w", err)
		}
	} else if err := checkConfigFile(m.path, raw); err != nil {
		return err
	}
	m.store.Load(next, configThresholds(next), m.store)
	m.engine.commitGroups(next, groups)
	m.monitor.Update(next)
	m.admin.Update(next)
	m.generation++
	m.admin.updateSaved(saved, restartFields(next, saved), m.revision())
	m.events.Resize(next.Log.RingSize)
	setLoggerLevel(m.engine.log, next.Log.Level)
	setLoggerLevel(m.monitor.log, next.Log.Level)
	setLoggerLevel(m.admin.log, next.Log.Level)
	plan.Commit()
	m.cfg, m.saved, m.raw = next, saved, append([]byte(nil), raw...)
	committed = true
	m.events.Add(Event{Level: "info", Kind: "config", Message: "配置与监听已原子更新"})
	return nil
}

func configThresholds(c *Config) Thresholds {
	return Thresholds{FailThreshold: c.Health.FailThreshold, RecoverThreshold: c.Health.RecoverThreshold}
}

type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return e.Message }
func apiErrorStatus(err error) int {
	var api *APIError
	if errors.As(err, &api) {
		return api.Status
	}
	var conflict *ListenConflictError
	if errors.As(err, &conflict) {
		return 409
	}
	return 500
}

// An external editor does not take m.mu. Compare bytes at transaction entry
// and again immediately before rename; another process can still race rename.
func checkConfigFile(path string, expected []byte) error {
	conflict := &APIError{http.StatusPreconditionFailed, "磁盘配置已变更；请先审阅并重载，再重新提交草稿"}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !info.Mode().IsRegular()) {
		return conflict
	}
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return conflict
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(b, expected) {
		return conflict
	}
	return nil
}

func saveConfigFile(path string, raw, old []byte) error {
	return saveConfigFileWithRename(path, raw, old, os.Rename)
}

func saveConfigFileWithRename(path string, raw, old []byte, rename func(string, string) error) error {
	staged, err := stageFile(path, raw)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	return commitStagedConfigFile(path, staged, old, rename)
}

// A failed final check or rename restores the previous .bak.
func commitStagedConfigFile(path, staged string, old []byte, rename func(string, string) error) error {
	bak := path + ".bak"
	prev, prevErr := os.ReadFile(bak)
	if prevErr != nil && !errors.Is(prevErr, os.ErrNotExist) {
		return prevErr
	}
	if err := checkConfigFile(path, old); err != nil {
		return err
	}
	if err := replaceFile(bak, old); err != nil {
		return err
	}
	commitErr := checkConfigFile(path, old)
	if commitErr == nil {
		commitErr = rename(staged, path)
	}
	if commitErr == nil {
		return nil
	}
	var restore error
	if prevErr == nil {
		restore = replaceFile(bak, prev)
	} else {
		restore = os.Remove(bak)
	}
	if restore != nil {
		return fmt.Errorf("%w；恢复 .bak 失败: %v", commitErr, restore)
	}
	return commitErr
}

func restoreConfigFile(path string, raw, failedDraft []byte) error {
	staged, err := stageFile(path, raw)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	if err := checkConfigFile(path, failedDraft); err != nil {
		return err
	}
	return os.Rename(staged, path)
}

func stageFile(path string, b []byte) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".linkgate-config-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	if err = f.Chmod(0o600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return "", err
	}
	return name, nil
}
func replaceFile(path string, b []byte) error {
	name, err := stageFile(path, b)
	if err != nil {
		return err
	}
	defer os.Remove(name)
	return os.Rename(name, path)
}
