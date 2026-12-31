package app

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"reflect"
	"strings"
)

// readWholeConfigBody also accepts a JSON wrapper without changing the existing
// raw YAML (including JSON-syntax YAML) input path.
func readWholeConfigBody(r *http.Request) ([]byte, error) {
	b, err := readConfigBody(r)
	if err != nil {
		return nil, err
	}
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media == "application/json" && bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
		fields, err := decodeObjectStrict(b)
		if err != nil {
			return nil, err
		}
		if value, found := fields["yaml"]; found {
			var yaml *string
			if len(fields) != 1 || json.Unmarshal(value, &yaml) != nil || yaml == nil {
				return nil, &APIError{http.StatusBadRequest, "配置 JSON 对象只接受 yaml 字符串"}
			}
			return []byte(*yaml), nil
		}
	}
	return b, nil
}

type configPreview struct {
	Revision         string            `json:"revision"`
	AffectedServices []serviceImpact   `json:"affected_services"`
	NewTLSSkipVerify []previewRouteRef `json:"new_tls_skip_verify"`
	PendingRestart   []string          `json:"pending_restart"`
}

type serviceImpact struct {
	Group  string `json:"group"`
	Change string `json:"change"`
}

type previewRouteRef struct {
	Group    string `json:"group"`
	Upstream string `json:"upstream"`
}

func (a *AdminServer) handleConfigPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST"})
		return
	}
	if a.manager == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "配置管理器未就绪"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	revision, err := configIfMatch(r, true)
	if err == nil {
		var raw []byte
		raw, err = readWholeConfigBody(r)
		if err == nil {
			var preview configPreview
			preview, err = a.manager.preview(raw, revision)
			if err == nil {
				writeJSON(w, http.StatusOK, preview)
				return
			}
		}
	}
	writeJSON(w, apiErrorStatus(err), map[string]any{"error": redactURLText(err.Error())})
}

func (m *ConfigManager) preview(raw []byte, revision string) (configPreview, error) {
	m.mu.Lock()
	if err := m.checkRevision(revision); err != nil {
		m.mu.Unlock()
		return configPreview{}, err
	}
	current, accepted := m.cfg, m.saved // immutable accepted generation
	m.mu.Unlock()

	next, err := decodeConfig(raw)
	if err == nil {
		next.applyDefaults()
		// Unlike Parse/Validate, this never resolves local CA material. Disk
		// changes, CA trust and OS port availability are checked only on commit.
		err = next.validate(false)
	}
	if err != nil {
		return configPreview{}, &APIError{validationStatus(err), err.Error()}
	}
	live, err := wholeConfigLive(current, accepted, next)
	if err != nil {
		return configPreview{}, err
	}
	if live != next {
		if err := live.validate(false); err != nil {
			return configPreview{}, &APIError{validationStatus(err), err.Error()}
		}
	}
	return previewDiff(accepted, next, revision, restartFields(live, next)), nil
}

func previewDiff(accepted, next *Config, revision string, pending []string) configPreview {
	out := configPreview{revision, []serviceImpact{}, []previewRouteRef{}, pending}
	// Global forwarding and probe defaults can impact every service, even if
	// its own definition did not change. Management/UI settings are not routes.
	globalChanged := accepted.Retry != next.Retry || accepted.Buffer != next.Buffer || !reflect.DeepEqual(accepted.Health, next.Health)
	oldGroups := make(map[string]*GroupConfig, len(accepted.Groups))
	for i := range accepted.Groups {
		g := &accepted.Groups[i]
		oldGroups[g.Name] = g
	}
	seen := make(map[string]bool, len(next.Groups))
	for i := range next.Groups {
		g := &next.Groups[i]
		seen[g.Name] = true
		old := oldGroups[g.Name]
		oldLines := make(map[string]UpstreamConfig)
		if old == nil {
			out.AffectedServices = append(out.AffectedServices, serviceImpact{g.Name, "added"})
		} else {
			if globalChanged || !reflect.DeepEqual(accepted.EffectiveHTTP(old), next.EffectiveHTTP(g)) || !samePreviewGroup(*old, *g) {
				out.AffectedServices = append(out.AffectedServices, serviceImpact{g.Name, "changed"})
			}
			for _, line := range old.Upstreams {
				oldLines[line.Name] = line
			}
		}
		for _, line := range g.Upstreams {
			target, insecure := unverifiedTarget(line)
			if !insecure {
				continue
			}
			prior := oldLines[line.Name]
			previousTarget, previouslyInsecure := unverifiedTarget(prior)
			// A path_mode/strict strip change alters the route identity and
			// drops its pause; mirror that path identity without reading CA.
			pathIdentityChanged := previewPathScope(old) != previewPathScope(g)
			if !previouslyInsecure || target != previousTarget || pathIdentityChanged || (!prior.IsEnabled() && line.IsEnabled()) {
				out.NewTLSSkipVerify = append(out.NewTLSSkipVerify, previewRouteRef{g.Name, line.Name})
			}
		}
	}
	for _, g := range accepted.Groups {
		if !seen[g.Name] {
			out.AffectedServices = append(out.AffectedServices, serviceImpact{g.Name, "removed"})
		}
	}
	return out
}

type previewPathIdentity struct {
	segments    bool
	stripPrefix string
}

// previewPathScope mirrors only the path fields that upstreamIdentity adds
// for segments mode. It never calls upstreamIdentity or opens CA material.
func previewPathScope(g *GroupConfig) previewPathIdentity {
	if g == nil || g.PathMode != pathModeSegments {
		return previewPathIdentity{}
	}
	return previewPathIdentity{segments: true, stripPrefix: strings.TrimSuffix(g.StripPrefix, "/")}
}

func samePreviewGroup(old, next GroupConfig) bool {
	oldLines, nextLines := old.Upstreams, next.Upstreams
	old.Upstreams, next.Upstreams = nil, nil
	if len(oldLines) != len(nextLines) || !reflect.DeepEqual(old, next) {
		return false
	}
	for i, previous := range oldLines {
		candidate := nextLines[i]
		// Loaded CA material is not part of the YAML comparison. Never call
		// upstreamIdentity here: its fallback can open the CA file.
		previous.tlsRootCAs, candidate.tlsRootCAs = nil, nil
		previous.tlsCAFingerprint, candidate.tlsCAFingerprint = "", ""
		if !reflect.DeepEqual(previous, candidate) {
			return false
		}
	}
	return true
}

type previewTarget struct {
	url, host, serverName string
	keepClientHost        bool
}

func unverifiedTarget(u UpstreamConfig) (previewTarget, bool) {
	if !u.TLSInsecureSkipVerify {
		return previewTarget{}, false
	}
	base, err := u.Base()
	if err != nil || base.Scheme != "https" {
		return previewTarget{}, false
	}
	host := u.Host
	if u.KeepClientHost {
		host = "" // The overridden Host is ignored in this mode.
	}
	return previewTarget{base.String(), host, u.TLSServerName, u.KeepClientHost}, true
}
