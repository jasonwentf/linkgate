package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

type UpdateDownloadStatus struct {
	State     string           `json:"state"`
	Candidate *UpdateCandidate `json:"candidate,omitempty"`
	StartedAt *time.Time       `json:"started_at,omitempty"`
	UpdatedAt *time.Time       `json:"updated_at,omitempty"`
	Error     *UpdateFailure   `json:"error,omitempty"`
	Received  int64            `json:"received"`
	Total     int64            `json:"total"`
}

// UpdateTransactionStatus is the deliberately path/ownership-free public view.
type UpdateTransactionStatus struct {
	ID               string          `json:"id"`
	Phase            UpdatePhase     `json:"phase"`
	Candidate        UpdateCandidate `json:"candidate"`
	RollbackAttempts int             `json:"rollback_attempts"`
	UpdatedAt        time.Time       `json:"updated_at"`
	Failure          string          `json:"failure,omitempty"`
}

type updateDownloadService struct {
	mu              sync.Mutex
	dataDir         string
	fetcher         *UpdateFetcher
	events          *EventLog
	status          UpdateDownloadStatus
	channel         UpdateChannel
	cancel          context.CancelFunc
	cancelRequested bool
}

func newUpdateDownloadService(dataDir string, events *EventLog) *updateDownloadService {
	return &updateDownloadService{dataDir: dataDir, events: events, fetcher: NewUpdateFetcher(compiledUpdateManifestVerifier()), status: UpdateDownloadStatus{State: "idle"}}
}

func (s *updateDownloadService) snapshot() *UpdateDownloadStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *updateDownloadService) snapshotLocked() *UpdateDownloadStatus {
	data, _ := json.Marshal(s.status)
	var status UpdateDownloadStatus
	_ = json.Unmarshal(data, &status)
	return &status
}

func updateProgressSnapshot(dataDir string, service *updateDownloadService) (*UpdateDownloadStatus, *UpdateTransactionStatus) {
	download := &UpdateDownloadStatus{State: "idle"}
	if service != nil {
		download = service.snapshot()
	}
	journal, err := ReadUpdateJournal(dataDir)
	if err != nil {
		download.Error = updateFailure("journal")
		if download.State != "downloading" {
			download.State = "error"
		}
		return download, nil
	}
	if journal == nil {
		return download, nil
	}
	transaction := &UpdateTransactionStatus{ID: journal.ID, Phase: journal.Phase, Candidate: journal.Verified.Candidate,
		RollbackAttempts: journal.RollbackAttempts, UpdatedAt: journal.UpdatedAt, Failure: journal.Failure}
	if download.State == "idle" && journal.Phase == UpdateVerified {
		candidate := journal.Verified.Candidate
		download.State, download.Candidate = "verified", &candidate
	}
	return download, transaction
}

func (u *updateService) downloadSelection(channel UpdateChannel) (UpdateSelection, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	status := u.status
	if status.State != "available" || status.Error != nil || status.CheckedAt == nil || time.Since(*status.CheckedAt) > updateTTL {
		return UpdateSelection{}, updateFailure("check_required")
	}
	if status.InstallMethod == "brew" {
		return UpdateSelection{}, updateFailure("managed_externally")
	}
	if channel == "" {
		switch u.goos {
		case "windows":
			channel = UpdateWindowsInno
		case "darwin":
			if status.InstallMethod == "dmg" {
				channel = UpdateMacOSDMG
			} else {
				channel = UpdateMacOSManual
			}
		case "linux":
			switch status.InstallMethod {
			case "rpm":
				channel = UpdateLinuxRPM
			case "tarball":
				channel = UpdateLinuxTar
			default:
				channel = UpdateLinuxDEB
			}
		}
	}
	if name, _ := updateTarget(channel, u.goos, u.goarch, status.Latest); name == "" {
		return UpdateSelection{}, updateFailure("channel")
	}
	for _, page := range u.pages {
		for _, release := range page.releases {
			if strings.TrimPrefix(release.Tag, "v") == status.Latest && !release.Draft && !release.Prerelease &&
				status.ReleaseURL == updateReleaseURL+"/tag/"+release.Tag {
				return UpdateSelection{Release: release.Tag, Draft: release.Draft, Prerelease: release.Prerelease,
					Assets: append([]UpdateReleaseAsset(nil), release.Assets...), CurrentVersion: status.Current, Channel: channel, GOOS: u.goos, GOARCH: u.goarch}, nil
			}
		}
	}
	return UpdateSelection{}, updateFailure("check_required")
}

func (s *updateDownloadService) start(selection UpdateSelection) (*UpdateDownloadStatus, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State == "downloading" {
		if s.channel != selection.Channel {
			return &UpdateDownloadStatus{State: "error", Error: updateFailure("busy")}, http.StatusConflict
		}
		return s.snapshotLocked(), http.StatusAccepted
	}
	if s.status.Error != nil && s.status.Error.RetryAt != nil && time.Now().Before(*s.status.Error.RetryAt) {
		return s.snapshotLocked(), http.StatusTooManyRequests
	}
	tx, err := OpenUpdateTransaction(s.dataDir, s.events)
	if err != nil {
		return &UpdateDownloadStatus{State: "error", Error: &UpdateFailure{Kind: updateFailureKind(err)}}, http.StatusConflict
	}
	if journal := tx.Journal(); journal != nil && !journal.Phase.terminal() {
		defer tx.Close()
		if c := journal.Verified.Candidate; journal.Phase == UpdateVerified && c.Release == selection.Release && c.Channel == selection.Channel && c.GOOS == selection.GOOS && c.GOARCH == selection.GOARCH {
			if _, err := tx.Verified(); err == nil {
				s.status = UpdateDownloadStatus{State: "verified", Candidate: &c}
				return s.snapshotLocked(), http.StatusOK
			}
		}
		return &UpdateDownloadStatus{State: "error", Error: updateFailure("transaction_active")}, http.StatusConflict
	}
	now := time.Now().UTC()
	s.channel = selection.Channel
	s.status = UpdateDownloadStatus{State: "downloading", StartedAt: &now, UpdatedAt: &now}
	if s.events != nil {
		s.events.Add(Event{Kind: "update", Level: "info", Message: "更新下载开始"})
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateDownloadBudget)
	s.cancel, s.cancelRequested = cancel, false
	go s.run(ctx, selection, tx)
	return s.snapshotLocked(), http.StatusAccepted
}

func (s *updateDownloadService) cancelDownload() *UpdateDownloadStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State == "downloading" && s.cancel != nil {
		s.cancelRequested = true
		s.cancel()
	}
	return s.snapshotLocked()
}

func (s *updateDownloadService) run(ctx context.Context, selection UpdateSelection, tx *UpdateTransaction) {
	// Clone the fetcher: callbacks belong to this attempt, never a later retry.
	fetcher := *s.fetcher
	asset, _ := updateTarget(selection.Channel, selection.GOOS, selection.GOARCH, strings.TrimPrefix(selection.Release, "v"))
	fetcher.progress = func(name string, received, total int64) {
		if name != asset {
			return
		}
		s.mu.Lock()
		s.status.Received, s.status.Total = received, total
		s.mu.Unlock()
	}
	verified, err := fetcher.Fetch(ctx, s.dataDir, selection)
	s.mu.Lock()
	defer s.mu.Unlock()
	// Serialize cancel and RecordVerified. A successful cancel can never install
	// an artifact which finished downloading concurrently with the click.
	if s.cancelRequested || ctx.Err() != nil {
		err = updateFailure("canceled")
	}
	if err == nil {
		err = tx.RecordVerified(verified)
	}
	closeErr := tx.Close()
	if err == nil {
		err = closeErr
	}
	s.cancel()
	s.cancel = nil
	if s.cancelRequested {
		s.status.State, s.status.Error = "canceled", nil
		return
	}
	now := time.Now().UTC()
	s.status.UpdatedAt = &now
	if err != nil {
		var failure *UpdateFailure
		if !errors.As(err, &failure) {
			failure = updateFailure("internal")
		}
		s.status.State, s.status.Error = "error", failure
		if s.events != nil {
			s.events.Add(Event{Kind: "update", Level: "warn", Message: "更新下载未就绪：" + failure.Kind})
		}
		return
	}
	candidate := verified.Candidate
	s.status.State, s.status.Candidate, s.status.Error = "verified", &candidate, nil
	if s.events != nil {
		s.events.Add(Event{Kind: "update", Level: "info", Message: "更新下载已校验；信任级别：" + string(candidate.Trust)})
	}
}

// No install/execute/recover endpoint is exposed. This endpoint only selects
// official artifacts and stages inert files. Platform confirmation stays local.
func (a *AdminServer) handleUpdateDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "只支持 POST 或 DELETE"})
		return
	}
	// Unlike the general admin API, a valid token alone never permits a remote
	// download trigger. Require a direct loopback peer and a loopback Host too.
	if !isLoopback(r.RemoteAddr) || !updateLocalHost(r.Host) || !updateDownloadOriginOK(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": updateFailure("local_only")})
		return
	}
	if r.Header.Get("X-Linkgate-Token") != a.token {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": updateFailure("token_required")})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 4097))
	if err != nil || len(body) > 4096 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": updateFailure("request")})
		return
	}
	var channel UpdateChannel
	if len(strings.TrimSpace(string(body))) > 0 {
		fields, err := decodeObjectStrict(body)
		if err != nil || len(fields) > 1 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": updateFailure("request")})
			return
		}
		for key, value := range fields {
			if key != "channel" || string(value) == "null" || json.Unmarshal(value, &channel) != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": updateFailure("request")})
				return
			}
		}
	}
	a.mu.Lock()
	if a.cfg.Admin.Disabled {
		a.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	if a.updater == nil {
		a.updater = newUpdateService(a.version, a.events)
	}
	updater := a.updater
	if a.updateDownload == nil {
		a.updateDownload = newUpdateDownloadService(a.cfg.DataDir, a.events)
	}
	service := a.updateDownload
	a.mu.Unlock()
	if r.Method == http.MethodDelete {
		writeJSON(w, http.StatusOK, map[string]any{"download": service.cancelDownload()})
		return
	}
	selection, err := updater.downloadSelection(channel)
	if err != nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": &UpdateFailure{Kind: updateFailureKind(err)}})
		return
	}
	status, code := service.start(selection)
	if code == http.StatusAccepted {
		w.Header().Set("Retry-After", "1")
	}
	if status.Error != nil && status.Error.RetryAt != nil {
		seconds := max(int64(1), int64(time.Until(*status.Error.RetryAt).Seconds())+1)
		w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	}
	writeJSON(w, code, map[string]any{"download": status})
}

func updateLocalHost(host string) bool {
	name, port, err := net.SplitHostPort(host)
	return err == nil && port != "" && isLoopbackHost(name)
}

func updateDownloadOriginOK(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	} // Native tray requests have no browser Origin.
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || !updateLocalHost(u.Host) {
		return false
	}
	_, requestPort, err := net.SplitHostPort(r.Host)
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return err == nil && u.Port() == requestPort && u.Scheme == scheme
}
