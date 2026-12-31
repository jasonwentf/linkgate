package app

import (
	"fmt"
	"net/http"
	"strings"
)

type configSnapshot struct {
	Path     string        `json:"path"`
	YAML     string        `json:"yaml"`
	Groups   []GroupConfig `json:"groups"`
	Revision string        `json:"revision"`
}

func (m *ConfigManager) revision() string {
	return fmt.Sprintf(`"%s-%d"`, m.instance, m.generation)
}

func (m *ConfigManager) snapshot() configSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return configSnapshot{m.path, string(m.raw), m.saved.Groups, m.revision()}
}

func (m *ConfigManager) checkRevision(expected string) error {
	if expected != "" && expected != m.revision() {
		return &APIError{http.StatusPreconditionFailed, "配置版本已过期；请保留草稿，重新读取并审阅差异"}
	}
	return nil
}

// Require the exact strong tag returned with the editing baseline. Wildcards,
// weak validators and lists are deliberately not accepted as baselines.
func configIfMatch(r *http.Request, required bool) (string, error) {
	values := r.Header.Values("If-Match")
	if len(values) == 0 {
		if required {
			return "", &APIError{http.StatusPreconditionRequired, "请先读取配置，并在 If-Match 中提交编辑基线版本"}
		}
		return "", nil
	}
	if len(values) == 1 {
		if v := strings.TrimSpace(values[0]); v != "" {
			return v, nil
		}
	}
	return "", &APIError{http.StatusPreconditionFailed, "If-Match 必须是单个配置版本"}
}
