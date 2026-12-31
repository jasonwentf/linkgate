package app

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"
)

type transferDraft struct {
	File         transferFile     `json:"file"`
	Choices      []transferChoice `json:"choices,omitempty"`
	AllowOrigins bool             `json:"allow_origins,omitempty"`
}

type transferApplyRequest struct {
	transferDraft
	PreviewToken string `json:"preview_token"`
}

type transferPreview struct {
	Revision     string                   `json:"revision"`
	Ready        bool                     `json:"ready"`
	PreviewToken string                   `json:"preview_token,omitempty"`
	Services     []transferServicePreview `json:"services"`
}

type transferServicePreview struct {
	ServiceID string                 `json:"service_id"`
	Action    string                 `json:"action"`
	Name      string                 `json:"name,omitempty"`
	Port      int                    `json:"port,omitempty"`
	Issues    []transferIssue        `json:"issues"`
	Warnings  []string               `json:"warnings"`
	Routes    []transferRoutePreview `json:"routes"`
}

type transferRoutePreview struct {
	RouteID   string `json:"route_id"`
	Origin    string `json:"origin,omitempty"`
	URLSource string `json:"url_source,omitempty"`
}

type transferIssue struct {
	Code    string `json:"code"`
	RouteID string `json:"route_id,omitempty"`
}

type transferApplied struct {
	Revision string   `json:"revision"`
	Added    []string `json:"added"`
}

var transferSchemas = func() map[string]*schemaNode {
	export := buildSchema(reflect.TypeFor[transferExportRequest]())
	preview := buildSchema(reflect.TypeFor[transferDraft]())
	apply := buildSchema(reflect.TypeFor[transferDraft]())
	apply.fields["preview_token"] = nil
	return map[string]*schemaNode{"export": export, "preview": preview, "apply": apply}
}()

// Check the wire shape in one bounded pass before encoding/json's permissive
// struct decoder (case folding, repeated keys, and null as a scalar zero value).
func transferJSONValue(d *json.Decoder, s *schemaNode, depth int) bool {
	if depth > 12 {
		return false
	}
	tok, err := d.Token()
	if err != nil || tok == nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		if s == nil || len(s.fields) == 0 {
			return false
		}
		seen := make(map[string]bool, len(s.fields))
		for d.More() {
			key, err := d.Token()
			k, ok := key.(string)
			child, known := s.fields[k]
			if err != nil || !ok || !known || seen[k] || !transferJSONValue(d, child, depth+1) {
				return false
			}
			seen[k] = true
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		if s == nil || s.fields != nil {
			return false
		}
		for count := 0; d.More(); count++ {
			if count >= transferMaxArray || !transferJSONValue(d, s.elem, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	default:
		return s == nil || s.fields != nil && len(s.fields) == 0 // Duration is a JSON string.
	}
}

func readTransferJSON(r *http.Request, action string, out any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, transferMaxBytes+1))
	if err != nil {
		return transferError(400, "invalid_transfer_json")
	}
	if len(raw) > transferMaxBytes {
		return transferError(413, "transfer_limit")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if !utf8.Valid(raw) || !transferJSONValue(d, transferSchemas[action], 0) {
		return transferError(400, "invalid_transfer_json_or_fields")
	}
	if _, err := d.Token(); err != io.EOF || json.Unmarshal(raw, out) != nil {
		return transferError(400, "invalid_transfer_json_or_fields")
	}
	if draft, ok := out.(*transferDraft); action == "preview" && ok {
		// Account for both the received envelope plus the credential and the
		// canonical envelope, which can expand escaping or default fields.
		digest := base64.RawURLEncoding.EncodeToString(make([]byte, sha256.Size))
		placeholder := digest + "." + digest
		if len(bytes.TrimSpace(raw))+len(`,"preview_token":""`)+len(placeholder) > transferMaxBytes {
			return transferError(413, "transfer_limit")
		}
		final, err := json.Marshal(transferApplyRequest{transferDraft: *draft, PreviewToken: placeholder})
		if err != nil || len(final) > transferMaxBytes {
			return transferError(413, "transfer_limit")
		}
	}
	return nil
}

func (a *AdminServer) handleTransfer(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeTransferError(w, transferError(405, "method_not_allowed"))
			return
		}
		if a.manager == nil {
			writeTransferError(w, transferError(503, "transfer_unavailable"))
			return
		}
		revision, err := configIfMatch(r, true)
		if err != nil {
			writeTransferError(w, err)
			return
		}
		if action == "export" {
			var req transferExportRequest
			if err := readTransferJSON(r, action, &req); err != nil {
				writeTransferError(w, err)
				return
			}
			cfg, err := a.manager.transferExportSnapshot(revision)
			if err != nil {
				writeTransferError(w, err)
				return
			}
			file, err := makeTransferFile(cfg, req)
			if err != nil {
				writeTransferError(w, err)
				return
			}
			if err := validateTransferFile(file); err != nil {
				writeTransferError(w, err)
				return
			}
			raw, err := json.Marshal(file)
			// Leave substantial space in the request envelope for local choices.
			if err != nil || len(raw) > transferMaxBytes/2 {
				writeTransferError(w, transferError(413, "transfer_limit"))
				return
			}
			w.Header().Set("ETag", revision)
			writeJSON(w, 200, struct {
				File json.RawMessage `json:"file"`
			}{raw})
			return
		}
		if action == "preview" {
			var draft transferDraft
			if err := readTransferJSON(r, action, &draft); err != nil {
				writeTransferError(w, err)
				return
			}
			p, err := a.manager.previewTransfer(revision, draft)
			if err != nil {
				writeTransferError(w, err)
				return
			}
			w.Header().Set("ETag", p.Revision)
			writeJSON(w, 200, p)
			return
		}
		var req transferApplyRequest
		if err := readTransferJSON(r, action, &req); err != nil {
			writeTransferError(w, err)
			return
		}
		result, err := a.manager.applyTransfer(revision, req)
		if err != nil {
			writeTransferError(w, err)
			return
		}
		w.Header().Set("ETag", result.Revision)
		writeJSON(w, 200, result)
	}
}

func writeTransferError(w http.ResponseWriter, err error) {
	status := apiErrorStatus(err)
	var api *APIError
	code := "transfer_failed"
	switch {
	case status == 412:
		code = "stale_revision"
	case status == 428:
		code = "revision_required"
	case status == 503:
		code = "transfer_unavailable"
	case errors.As(err, &api):
		// Only transfer-owned errors reach this branch; transaction errors are
		// mapped before this boundary and may contain arbitrary config values.
		code = api.Message
	case status == 409:
		code = "listen_unavailable"
	}
	writeJSON(w, status, map[string]string{"error": code})
}

func (m *ConfigManager) transferExportSnapshot(revision string) (*Config, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errManagerClosed()
	}
	if err := m.checkRevision(revision); err != nil {
		return nil, err
	}
	return m.saved, nil
}

// Authenticate the typed draft separately from the relevant pause snapshot so
// the caller can tell an edited draft from a changed destination runtime state.
func (m *ConfigManager) transferMAC(value any) string {
	body, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(m.transferKey))
	mac.Write(body)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (m *ConfigManager) transferDraftMAC(revision string, draft transferDraft) string {
	return m.transferMAC(struct {
		Revision string
		Draft    transferDraft
	}{revision, draft})
}

func (m *ConfigManager) transferPauseMAC(draftMAC string, pauses transferPauseSnapshot, additions []GroupConfig) string {
	type line struct {
		Change uint64
		Paused bool
	}
	var relevant [][]line
	for _, group := range additions {
		for _, u := range group.Upstreams {
			if !u.IsEnabled() {
				continue
			}
			var target []line
			for _, item := range pauses[transferEndpoint(u)] {
				target = append(target, line{item.change, item.paused})
			}
			relevant = append(relevant, target)
		}
	}
	return m.transferMAC(struct {
		DraftMAC string
		Relevant [][]line
	}{draftMAC, relevant})
}

func (m *ConfigManager) previewTransfer(revision string, draft transferDraft) (transferPreview, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return transferPreview{}, errManagerClosed()
	}
	if err := m.checkRevision(revision); err != nil {
		m.mu.Unlock()
		return transferPreview{}, err
	}
	saved, live := m.saved, m.cfg // immutable accepted generations
	pauses := m.store.transferPauses(live)
	m.mu.Unlock()
	p, additions, err := planTransfer(saved, live, pauses, draft)
	if err != nil {
		return transferPreview{}, err
	}
	p.Revision = revision
	if p.Ready {
		draftMAC := m.transferDraftMAC(revision, draft)
		p.PreviewToken = draftMAC + "." + m.transferPauseMAC(draftMAC, pauses, additions)
	}
	return p, nil
}

func (m *ConfigManager) applyTransfer(revision string, req transferApplyRequest) (transferApplied, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkWrite(revision); err != nil {
		return transferApplied{}, err
	}
	draftMAC, pauseMAC, ok := strings.Cut(req.PreviewToken, ".")
	if !ok || !hmac.Equal([]byte(draftMAC), []byte(m.transferDraftMAC(revision, req.transferDraft))) {
		return transferApplied{}, transferError(409, "preview_mismatch")
	}
	pauses := m.store.transferPauses(m.cfg)
	p, additions, err := planTransfer(m.saved, m.cfg, nil, req.transferDraft)
	if err != nil {
		return transferApplied{}, err
	}
	if !p.Ready {
		return transferApplied{}, transferError(409, "preview_not_ready")
	}
	checkPauses := func(pauses transferPauseSnapshot) error {
		if !hmac.Equal([]byte(pauseMAC), []byte(m.transferPauseMAC(draftMAC, pauses, additions))) {
			return transferError(409, "preview_pause_changed")
		}
		for _, g := range additions {
			for _, u := range g.Upstreams {
				if u.IsEnabled() && pauses.paused(u) {
					return transferError(409, "preview_pause_changed")
				}
			}
		}
		return nil
	}
	if err := checkPauses(pauses); err != nil {
		return transferApplied{}, err
	}
	saved, live := transferCandidates(m.saved, m.cfg, additions)
	raw, err := saved.Marshal()
	if err != nil {
		return transferApplied{}, transferError(500, "transfer_save_failed")
	}
	// Existing in-memory routes retain their already validated CA snapshots.
	// No new route coming from transfer can refer to a local trust file.
	if err = m.publishWithOptions(raw, live, saved, true, false, func() error {
		return checkPauses(m.store.transferPauses(m.cfg))
	}); err != nil {
		var api *APIError
		if errors.As(err, &api) && api.Message == "preview_pause_changed" {
			return transferApplied{}, api
		}
		switch apiErrorStatus(err) {
		case 412:
			return transferApplied{}, transferError(412, "stale_revision")
		case 409:
			return transferApplied{}, transferError(409, "listen_unavailable")
		default:
			return transferApplied{}, transferError(500, "transfer_save_failed")
		}
	}
	result := transferApplied{Revision: m.revision(), Added: make([]string, 0, len(additions))}
	for _, g := range additions {
		result.Added = append(result.Added, g.Name)
	}
	return result, nil
}
