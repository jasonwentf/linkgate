package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type UpdatePhase string

const (
	UpdateVerified      UpdatePhase = "verified"
	UpdateSnapshotReady UpdatePhase = "snapshot_ready"
	UpdateSwitching     UpdatePhase = "switching"
	UpdateVerifying     UpdatePhase = "verifying"
	UpdateCommitted     UpdatePhase = "committed"
	UpdateRestoring     UpdatePhase = "restoring"
	UpdateRestored      UpdatePhase = "restored"
	UpdateManualRepair  UpdatePhase = "manual_repair"
)

// UpdateProcessIdentity must identify the actual owner of the management socket,
// not merely an executable with a matching name. Instance is a process birth ID
// (e.g. PID + OS start time); PID alone is not sufficient because it can be reused.
type UpdateProcessIdentity struct {
	PID        int    `json:"pid"`
	Instance   string `json:"instance"`
	Owner      string `json:"owner"` // Stable UID/SID, never a domain/account name.
	Executable string `json:"executable"`
}

type UpdateComponentState struct {
	Name    string `json:"name"`
	Running bool   `json:"running"`
}

// UpdateBaseline contains no admin token. Collect it while the old service is
// healthy; platform code verifies channel, launch ownership and all components.
type UpdateBaseline struct {
	Channel       UpdateChannel          `json:"channel"`
	Version       string                 `json:"version"`
	ProgramSHA256 string                 `json:"program_sha256"`
	Process       UpdateProcessIdentity  `json:"process"`
	ConfigPath    string                 `json:"config_path"`
	ConfigSHA256  string                 `json:"config_sha256"`
	LaunchMethod  string                 `json:"launch_method"`
	Components    []UpdateComponentState `json:"components"`
	Healthy       bool                   `json:"healthy"`
}

// OfflineReady is the platform's assertion that Files contains the WHOLE recovery
// set: programs, original configuration, launcher/registration/installer metadata.
// The core verifies every listed byte, but cannot infer platform completeness.
type UpdateSnapshot struct {
	Directory    string       `json:"directory"`
	Files        []UpdateFile `json:"files"`
	OfflineReady bool         `json:"offline_ready"`
}

type UpdateTransition struct {
	Phase UpdatePhase `json:"phase"`
	At    time.Time   `json:"at"`
}

// UpdateJournal is private on disk. Do not return it verbatim through the API or
// log it: baseline paths and process ownership are local implementation details.
type UpdateJournal struct {
	SchemaVersion    int                `json:"schema_version"`
	ID               string             `json:"id"`
	Phase            UpdatePhase        `json:"phase"`
	Verified         VerifiedUpdate     `json:"verified"`
	Baseline         *UpdateBaseline    `json:"baseline,omitempty"`
	Snapshot         *UpdateSnapshot    `json:"snapshot,omitempty"`
	RollbackAttempts int                `json:"rollback_attempts"`
	Failure          string             `json:"failure,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
	History          []UpdateTransition `json:"history"`
}

func (p UpdatePhase) terminal() bool { return p == UpdateCommitted || p == UpdateRestored }

// UpdateTransaction holds an OS advisory lock until Close, including during
// callbacks. It can be reopened by an independent helper after the kernel exits.
// A crash releases the OS lock, never the journal. Do not unlink the lock file.
type UpdateTransaction struct {
	mu       sync.Mutex
	root     string
	lock     *os.File
	journal  *UpdateJournal
	events   *EventLog
	poisoned bool // persistence may have partially completed; close and reopen
}

func OpenUpdateTransaction(dataDir string, events *EventLog) (*UpdateTransaction, error) {
	root, err := prepareUpdateDirectory(dataDir)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(root, "transaction.lock")
	if info, err := os.Lstat(lockPath); err == nil && !info.Mode().IsRegular() {
		return nil, updateFailure("storage")
	}
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, updateFailure("storage")
	}
	if err := secureUpdatePath(lockPath, false); err != nil {
		file.Close()
		return nil, err
	}
	if err := lockUpdateFile(file); err != nil {
		file.Close()
		return nil, err
	}
	journal, err := ReadUpdateJournal(dataDir)
	if err != nil {
		unlockUpdateFile(file)
		file.Close()
		return nil, err
	}
	return &UpdateTransaction{root: root, lock: file, journal: journal, events: events}, nil
}

func (t *UpdateTransaction) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lock == nil {
		return nil
	}
	unlockUpdateFile(t.lock)
	err := t.lock.Close()
	t.lock = nil
	if err != nil {
		return updateFailure("storage")
	}
	return nil
}

func cloneUpdateJournal(journal *UpdateJournal) *UpdateJournal {
	if journal == nil {
		return nil
	}
	data, _ := json.Marshal(journal)
	var copy UpdateJournal
	_ = json.Unmarshal(data, &copy)
	return &copy
}

func (t *UpdateTransaction) Journal() *UpdateJournal {
	t.mu.Lock()
	defer t.mu.Unlock()
	return cloneUpdateJournal(t.journal)
}

func (t *UpdateTransaction) usable() error {
	if t.lock == nil || t.poisoned {
		return updateFailure("transaction_closed")
	}
	return nil
}

// ReadUpdateJournal is read-only: no directory, lock or journal is created.
func ReadUpdateJournal(dataDir string) (*UpdateJournal, error) {
	root, err := filepath.Abs(updateDirectory(dataDir))
	if err != nil {
		return nil, updateFailure("journal")
	}
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, updateFailure("journal")
	}
	filename := filepath.Join(root, "transaction.json")
	info, err = os.Lstat(filename)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > updateMaxMetadataSize {
		return nil, updateFailure("journal")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, updateFailure("journal")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, updateFailure("journal")
	}
	data, err := io.ReadAll(io.LimitReader(file, updateMaxMetadataSize+1))
	if err != nil || int64(len(data)) > updateMaxMetadataSize {
		return nil, updateFailure("journal")
	}
	var journal UpdateJournal
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&journal) != nil || decoder.Decode(new(any)) != io.EOF || !validUpdateJournal(&journal, root) {
		return nil, updateFailure("journal")
	}
	return &journal, nil
}

func validUpdateJournal(j *UpdateJournal, root string) bool {
	if j.SchemaVersion != 1 || len(j.ID) != 32 || j.Verified.Candidate.validate() != nil ||
		j.CreatedAt.IsZero() || j.UpdatedAt.Before(j.CreatedAt) || len(j.History) == 0 || len(j.History) > 32 ||
		j.History[0].Phase != UpdateVerified || j.History[len(j.History)-1].Phase != j.Phase ||
		j.RollbackAttempts < 0 || j.RollbackAttempts > 1 ||
		filepath.Dir(j.Verified.Directory) != root || !strings.HasPrefix(filepath.Base(j.Verified.Directory), "stage-") {
		return false
	}
	if _, err := hex.DecodeString(j.ID); err != nil {
		return false
	}
	if j.Phase == UpdateRestoring && j.RollbackAttempts != 1 {
		return false
	}
	switch j.Failure {
	case "", "candidate", "ownership", "baseline_changed", "snapshot", "rollback_exhausted", "restore_failed", "restore_incomplete":
	default:
		return false
	}
	for index, entry := range j.History {
		if entry.At.Before(j.CreatedAt) || entry.At.After(j.UpdatedAt) {
			return false
		}
		if index > 0 && (entry.At.Before(j.History[index-1].At) || !validUpdateTransition(j.History[index-1].Phase, entry.Phase)) {
			return false
		}
	}
	switch j.Phase {
	case UpdateVerified, UpdateManualRepair:
	case UpdateSnapshotReady, UpdateSwitching, UpdateVerifying, UpdateCommitted, UpdateRestoring, UpdateRestored:
		if j.Baseline == nil || j.Snapshot == nil || validateUpdateBaseline(*j.Baseline, j.Verified.Candidate) != nil {
			return false
		}
	default:
		return false
	}
	return true
}

func validUpdateTransition(from, to UpdatePhase) bool {
	switch from {
	case UpdateVerified:
		return to == UpdateSnapshotReady || to == UpdateManualRepair
	case UpdateSnapshotReady:
		return to == UpdateSwitching || to == UpdateRestored || to == UpdateManualRepair
	case UpdateSwitching:
		return to == UpdateVerifying || to == UpdateRestoring || to == UpdateRestored || to == UpdateManualRepair
	case UpdateVerifying:
		return to == UpdateCommitted || to == UpdateRestoring || to == UpdateRestored || to == UpdateManualRepair
	case UpdateRestoring:
		return to == UpdateRestored || to == UpdateManualRepair
	}
	return false
}

func (t *UpdateTransaction) persist(journal *UpdateJournal) error {
	if err := t.usable(); err != nil {
		return err
	}
	next := cloneUpdateJournal(journal)
	next.UpdatedAt = time.Now().UTC()
	if len(next.History) == 0 || next.History[len(next.History)-1].Phase != next.Phase {
		next.History = append(next.History, UpdateTransition{Phase: next.Phase, At: next.UpdatedAt})
	}
	if !validUpdateJournal(next, t.root) {
		return updateFailure("journal")
	}
	data, err := json.Marshal(next)
	if err != nil || int64(len(data)) > updateMaxMetadataSize {
		return updateFailure("journal")
	}
	file, err := os.CreateTemp(t.root, "journal-")
	if err != nil {
		return updateFailure("storage")
	}
	if secureUpdatePath(file.Name(), false) != nil {
		file.Close()
		return updateFailure("storage")
	}
	_, writeErr := file.Write(data)
	syncErr, closeErr := file.Sync(), file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return updateFailure("storage")
	}
	if err := replaceUpdateJournal(file.Name(), filepath.Join(t.root, "transaction.json")); err != nil {
		t.poisoned = true
		return updateFailure("storage")
	}
	if err := syncUpdateDirectory(t.root); err != nil {
		t.poisoned = true
		return updateFailure("storage")
	}
	t.journal = next
	if t.events != nil {
		level := "info"
		if next.Phase == UpdateManualRepair {
			level = "error"
		}
		t.events.Add(Event{Kind: "update", Level: level, Message: "更新事务阶段：" + string(next.Phase)})
	}
	return nil
}

func (t *UpdateTransaction) RecordVerified(verified VerifiedUpdate) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.journal != nil && !t.journal.Phase.terminal() {
		return updateFailure("transaction_active")
	}
	if err := validateVerifiedUpdate(t.root, verified); err != nil {
		return err
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return updateFailure("internal")
	}
	now := time.Now().UTC()
	return t.persist(&UpdateJournal{SchemaVersion: 1, ID: hex.EncodeToString(id[:]), Phase: UpdateVerified,
		Verified: verified, CreatedAt: now, UpdatedAt: now})
}

func validateVerifiedUpdate(root string, verified VerifiedUpdate) error {
	if verified.Candidate.validate() != nil || !updateChildDirectory(root, verified.Directory, "stage-") {
		return updateFailure("candidate")
	}
	_, expected := updateTarget(verified.Candidate.Channel, verified.Candidate.GOOS, verified.Candidate.GOARCH, verified.Candidate.Version)
	wanted := map[string]bool{verified.Candidate.AssetName: true}
	for _, name := range expected {
		wanted[name] = true
	}
	if len(verified.Files) != len(wanted) {
		return updateFailure("candidate")
	}
	seen := make(map[string]bool)
	for _, file := range verified.Files {
		if !wanted[file.Name] || seen[file.Name] || file.Size <= 0 || file.Size > updateMaxAssetSize {
			return updateFailure("candidate")
		}
		if file.Name == verified.Candidate.AssetName && (file.Size != verified.Candidate.Size || file.SHA256 != verified.Candidate.SHA256) {
			return updateFailure("candidate")
		}
		seen[file.Name] = true
		if err := verifyUpdateFile(filepath.Join(verified.Directory, file.Name), file); err != nil {
			return err
		}
	}
	return nil
}

// Verified revalidates staged bytes immediately before handing them to a helper.
func (t *UpdateTransaction) Verified() (VerifiedUpdate, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return VerifiedUpdate{}, err
	}
	if t.journal == nil {
		return VerifiedUpdate{}, updateFailure("phase")
	}
	copy := cloneUpdateJournal(t.journal).Verified
	if err := validateVerifiedUpdate(t.root, copy); err != nil {
		return VerifiedUpdate{}, err
	}
	return copy, nil
}

func (t *UpdateTransaction) NewSnapshotDirectory() (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return "", err
	}
	if t.journal == nil || t.journal.Phase != UpdateVerified {
		return "", updateFailure("phase")
	}
	directory, err := os.MkdirTemp(t.root, "snapshot-")
	if err != nil || secureUpdatePath(directory, true) != nil {
		return "", updateFailure("storage")
	}
	return directory, nil
}

func validateUpdateBaseline(b UpdateBaseline, candidate UpdateCandidate) error {
	local, remote := updateLocalVersion.FindStringSubmatch(b.Version), updateStableVersion.FindStringSubmatch(candidate.Version)
	if !b.Healthy || b.Channel != candidate.Channel || local == nil || remote == nil ||
		compareUpdateVersion(local, remote) > 0 || compareUpdateVersion(local, remote) == 0 && local[4] == "" ||
		!validUpdateDigest(b.ProgramSHA256) || !validUpdateDigest(b.ConfigSHA256) ||
		!filepath.IsAbs(b.ConfigPath) || !validUpdateProcess(b.Process) || b.LaunchMethod == "" || len(b.Components) == 0 {
		return updateFailure("baseline")
	}
	seen := make(map[string]bool)
	for _, component := range b.Components {
		if component.Name == "" || seen[component.Name] {
			return updateFailure("baseline")
		}
		seen[component.Name] = true
	}
	return nil
}

func validUpdateProcess(p UpdateProcessIdentity) bool {
	return p.PID > 0 && p.Instance != "" && p.Owner != "" && filepath.IsAbs(p.Executable)
}

func validateUpdateSnapshot(root string, snapshot UpdateSnapshot) error {
	if !snapshot.OfflineReady || !updateChildDirectory(root, snapshot.Directory, "snapshot-") || len(snapshot.Files) == 0 || len(snapshot.Files) > 256 {
		return updateFailure("snapshot")
	}
	seen := make(map[string]bool)
	for _, file := range snapshot.Files {
		if !safeUpdateArchiveName(file.Name) || strings.Contains(file.Name, "/") || seen[file.Name] || file.Size < 0 || file.Size > updateMaxAssetSize {
			return updateFailure("snapshot")
		}
		seen[file.Name] = true
		if err := verifyUpdateFile(filepath.Join(snapshot.Directory, file.Name), file); err != nil {
			return err
		}
	}
	return nil
}

func (t *UpdateTransaction) SnapshotReady(baseline UpdateBaseline, snapshot UpdateSnapshot) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.journal == nil || t.journal.Phase != UpdateVerified {
		return updateFailure("phase")
	}
	if err := validateUpdateBaseline(baseline, t.journal.Verified.Candidate); err != nil {
		return err
	}
	if err := validateVerifiedUpdate(t.root, t.journal.Verified); err != nil {
		return err
	}
	if err := validateUpdateSnapshot(t.root, snapshot); err != nil {
		return err
	}
	if err := checkUpdateSpace(t.root, updateMaxMetadataSize); err != nil {
		return err
	}
	for _, entry := range snapshot.Files {
		filename := filepath.Join(snapshot.Directory, entry.Name)
		if secureUpdatePath(filename, false) != nil {
			return updateFailure("storage")
		}
		file, err := os.OpenFile(filename, os.O_RDWR, 0)
		if err != nil {
			return updateFailure("storage")
		}
		syncErr, closeErr := file.Sync(), file.Close()
		if syncErr != nil || closeErr != nil {
			return updateFailure("storage")
		}
	}
	if syncUpdateDirectory(snapshot.Directory) != nil {
		return updateFailure("storage")
	}
	next := cloneUpdateJournal(t.journal)
	next.Phase, next.Baseline, next.Snapshot = UpdateSnapshotReady, &baseline, &snapshot
	return t.persist(next)
}

// StartSwitch must succeed durably BEFORE stopping any component or replacing a file.
func (t *UpdateTransaction) StartSwitch() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.journal == nil || t.journal.Phase != UpdateSnapshotReady {
		return updateFailure("phase")
	}
	if err := validateUpdateSnapshot(t.root, *t.journal.Snapshot); err != nil {
		return err
	}
	if err := validateVerifiedUpdate(t.root, t.journal.Verified); err != nil {
		return err
	}
	next := cloneUpdateJournal(t.journal)
	next.Phase = UpdateSwitching
	return t.persist(next)
}

func (t *UpdateTransaction) StartVerification() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.journal == nil || t.journal.Phase != UpdateSwitching {
		return updateFailure("phase")
	}
	next := cloneUpdateJournal(t.journal)
	next.Phase = UpdateVerifying
	return t.persist(next)
}

func (t *UpdateTransaction) Commit(ctx context.Context, expected UpdateHealthExpectation, probe UpdateHealthProbe) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.journal == nil || t.journal.Phase != UpdateVerifying {
		return updateFailure("phase")
	}
	return t.commit(ctx, expected, probe)
}

func (t *UpdateTransaction) commit(ctx context.Context, expected UpdateHealthExpectation, probe UpdateHealthProbe) error {
	if err := matchUpdateHealthBaseline(*t.journal, expected); err != nil {
		return err
	}
	if err := CheckUpdateHealth(ctx, expected, probe); err != nil {
		return err
	}
	next := cloneUpdateJournal(t.journal)
	next.Phase, next.Failure = UpdateCommitted, ""
	return t.persist(next)
}

// UpdateRecoveryObservation is collected from actual files AND live processes by
// platform code. OriginalRuntime must include original config/ownership and each
// component's original running/stopped state, not just a responding HTTP port.
type UpdateRecoveryObservation struct {
	OriginalFiles   bool
	OriginalRuntime bool
	TargetFiles     bool
}

// Hooks run while the OS lock and transaction mutex are held. They must honor
// context cancellation and must not reenter methods on the same transaction.
type UpdateRecoveryHooks struct {
	Observe      func(context.Context, UpdateJournal) (UpdateRecoveryObservation, error)
	TargetHealth func(context.Context, UpdateJournal) (UpdateHealthExpectation, UpdateHealthProbe, error)
	// Restore must be offline and idempotent. Reopening a journal in restoring
	// resumes the SAME rollback after power loss; a returned failure is terminal.
	// It must never download or invoke a new installation transaction.
	Restore func(context.Context, UpdateJournal) error
}

// Recover never downloads or installs. Pre-switch snapshots are abandoned only
// after observing the original intact state; mixed installs restore the snapshot.
// A failed rollback is never automatically retried, even after a restart.
func (t *UpdateTransaction) Recover(ctx context.Context, hooks UpdateRecoveryHooks) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.usable(); err != nil {
		return err
	}
	if t.journal == nil || t.journal.Phase.terminal() {
		return nil
	}
	if t.journal.Phase == UpdateManualRepair {
		return updateFailure("manual_repair")
	}
	if t.journal.Phase == UpdateVerified {
		if err := validateVerifiedUpdate(t.root, t.journal.Verified); err != nil {
			return t.manual("candidate")
		}
		return nil // Download only; no installation has begun and no process is touched.
	}
	if hooks.Observe == nil {
		return t.manual("ownership")
	}
	observation, err := hooks.Observe(ctx, *cloneUpdateJournal(t.journal))
	if err != nil {
		return t.manual("ownership")
	}
	if observation.OriginalFiles && observation.OriginalRuntime {
		next := cloneUpdateJournal(t.journal)
		next.Phase, next.Failure = UpdateRestored, ""
		return t.persist(next)
	}
	if t.journal.Phase == UpdateSnapshotReady {
		return t.manual("baseline_changed")
	}
	if (t.journal.Phase == UpdateSwitching || t.journal.Phase == UpdateVerifying) && observation.TargetFiles && hooks.TargetHealth != nil {
		expected, probe, err := hooks.TargetHealth(ctx, *cloneUpdateJournal(t.journal))
		if err == nil && matchUpdateHealthBaseline(*t.journal, expected) == nil {
			if t.journal.Phase == UpdateSwitching {
				next := cloneUpdateJournal(t.journal)
				next.Phase = UpdateVerifying
				if err := t.persist(next); err != nil {
					return err
				}
			}
			if err := t.commit(ctx, expected, probe); err == nil {
				return nil
			} else if t.poisoned {
				return err
			}
		}
	}
	if ctx.Err() != nil {
		return updateFailure("canceled")
	}
	if hooks.Restore == nil || validateUpdateSnapshot(t.root, *t.journal.Snapshot) != nil {
		return t.manual("snapshot")
	}
	if t.journal.Phase != UpdateRestoring {
		if t.journal.RollbackAttempts != 0 {
			return t.manual("rollback_exhausted")
		}
		next := cloneUpdateJournal(t.journal)
		next.Phase, next.RollbackAttempts = UpdateRestoring, 1
		if err := t.persist(next); err != nil {
			return err
		}
	}
	if err := hooks.Restore(ctx, *cloneUpdateJournal(t.journal)); err != nil {
		return t.manual("restore_failed")
	}
	observation, err = hooks.Observe(ctx, *cloneUpdateJournal(t.journal))
	if err != nil || !observation.OriginalFiles || !observation.OriginalRuntime {
		return t.manual("restore_incomplete")
	}
	next := cloneUpdateJournal(t.journal)
	next.Phase, next.Failure = UpdateRestored, ""
	return t.persist(next)
}

func (t *UpdateTransaction) manual(reason string) error {
	next := cloneUpdateJournal(t.journal)
	next.Phase, next.Failure = UpdateManualRepair, reason
	if err := t.persist(next); err != nil {
		return err
	}
	return updateFailure("manual_repair")
}
