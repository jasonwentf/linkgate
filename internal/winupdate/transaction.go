// Package winupdate implements the per-user Inno update protocol. The controller
// is platform-neutral so its failure and recovery paths run in ordinary Go tests.
package winupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"linkgate/internal/app"
)

var (
	ErrIdentity  = errors.New("更新归属核验失败；仅支持当前用户默认目录的 x64 向导安装，且原托盘和内核必须健康运行")
	ErrSelection = errors.New("已确认的更新事务或版本已变化；请重新检查更新")
	ErrSnapshot  = errors.New("离线恢复快照不完整或已变化；未继续切换")
	ErrPlatform  = errors.New("Windows 本机更新操作失败；请保留更新事务以便修复")
)

// Selection is frozen at confirmation. Never select a new version in the helper.
type Selection struct {
	TransactionID string            `json:"transaction_id"`
	Version       string            `json:"version"`
	Channel       app.UpdateChannel `json:"channel"`
}

func (s Selection) Matches(j *app.UpdateJournal) bool {
	return j != nil && j.ID == s.TransactionID && j.Verified.Candidate.Version == s.Version &&
		s.Channel == app.UpdateWindowsInno && j.Verified.Candidate.Channel == s.Channel &&
		j.Verified.Candidate.GOOS == "windows" && j.Verified.Candidate.GOARCH == "amd64"
}

type Identity struct {
	SID, Architecture, InstallDir, DefaultDir, InnoDir, InnoVersion string
	Config, MetadataConfig, KernelConfig, TrayConfig, Caller        string
	Kernel, Tray                                                    app.UpdateProcessIdentity
	SocketPID                                                       int
	HasTray, Elevated                                               bool
}

func SamePath(a, b string) bool {
	clean := func(s string) string { return strings.TrimSuffix(path.Clean(strings.ReplaceAll(s, `\`, "/")), "/") }
	return a != "" && b != "" && strings.EqualFold(clean(a), clean(b))
}

func ValidateIdentity(i Identity) error {
	if i.SID == "" || i.Architecture != "amd64" || i.Elevated || !i.HasTray || i.InnoVersion == "" ||
		!SamePath(i.InstallDir, i.DefaultDir) || !SamePath(i.InstallDir, i.InnoDir) ||
		!SamePath(i.Caller, filepath.Join(i.InstallDir, "linkgate-tray.exe")) ||
		!SamePath(i.Config, i.MetadataConfig) || !SamePath(i.Config, i.KernelConfig) || !SamePath(i.Config, i.TrayConfig) ||
		i.Kernel.Owner != i.SID || i.Tray.Owner != i.SID || i.Kernel.PID <= 0 || i.Tray.PID <= 0 ||
		i.Kernel.Instance == "" || i.Tray.Instance == "" || i.Kernel.PID != i.SocketPID ||
		!SamePath(i.Kernel.Executable, filepath.Join(i.InstallDir, "linkgate.exe")) ||
		!SamePath(i.Tray.Executable, filepath.Join(i.InstallDir, "linkgate-tray.exe")) {
		return ErrIdentity
	}
	return nil
}

// Operations never expose native errors, which can contain profile names. The
// persistent transaction owns the phase; the installer must not mark it healthy.
type Operations interface {
	Baseline(context.Context) (app.UpdateBaseline, error)
	Snapshot(context.Context, string) (app.UpdateSnapshot, error)
	ArmRecovery(context.Context, app.UpdateJournal) error
	Install(context.Context, app.VerifiedUpdate, app.UpdateJournal) error
	Start(context.Context, app.UpdateJournal) error
	Health(context.Context, app.UpdateJournal) (app.UpdateHealthExpectation, app.UpdateHealthProbe, error)
	Recovery() app.UpdateRecoveryHooks
	Finish(context.Context, app.UpdateJournal) error
}

func Execute(ctx context.Context, dataDir string, selected Selection, ops Operations, recoverOnly bool) error {
	tx, err := app.OpenUpdateTransaction(dataDir, nil)
	if err != nil {
		return err
	}
	defer tx.Close()
	j := tx.Journal()
	if !selected.Matches(j) {
		return ErrSelection
	}
	if j.Phase == app.UpdateCommitted || j.Phase == app.UpdateRestored {
		return ops.Finish(ctx, *j)
	}
	if recoverOnly || j.Phase != app.UpdateVerified {
		if guard, ok := ops.(interface {
			RecoveryReady(context.Context, app.UpdateJournal) error
		}); ok {
			if err := guard.RecoveryReady(ctx, *j); err != nil {
				return err
			}
		}
		err := tx.Recover(ctx, ops.Recovery())
		if err != nil {
			return err
		}
		j = tx.Journal()
		if j.Phase == app.UpdateCommitted || j.Phase == app.UpdateRestored {
			return ops.Finish(ctx, *j)
		}
		return nil
	}
	verified, err := tx.Verified()
	if err != nil {
		return err
	}
	// No SHA256-only package is executable through this channel.
	if verified.Candidate.Trust != app.UpdateTrustSigned {
		return errors.New("此安装包未通过发布清单签名认证；只能打开官方发布页")
	}
	baseline, err := ops.Baseline(ctx)
	if err != nil {
		return err
	}
	directory, err := tx.NewSnapshotDirectory()
	if err != nil {
		return err
	}
	snapshot, err := ops.Snapshot(ctx, directory)
	if err != nil {
		return err
	}
	if err = ValidateSnapshot(snapshot); err != nil {
		return err
	}
	if err = tx.SnapshotReady(baseline, snapshot); err != nil {
		return err
	}
	// Recovery registration is durable before any component can be stopped. A
	// crash in snapshot_ready is reconciled without touching the old installation.
	if err = ops.ArmRecovery(ctx, *tx.Journal()); err != nil {
		return err
	}
	if err = tx.StartSwitch(); err != nil {
		return err
	}
	verified, err = tx.Verified()
	if err == nil {
		err = ops.Install(ctx, verified, *tx.Journal())
	}
	if err == nil {
		err = tx.StartVerification()
	}
	if err == nil {
		healthCtx, cancel := context.WithTimeout(ctx, app.UpdateHealthBudget)
		err = ops.Start(healthCtx, *tx.Journal())
		if err == nil {
			expected, probe, healthErr := ops.Health(healthCtx, *tx.Journal())
			err = healthErr
			if err == nil {
				err = tx.Commit(healthCtx, expected, probe)
			}
		}
		cancel()
	}
	if err != nil {
		// The normal failure path gets exactly one rollback, not another 30-second
		// attempt to bless a failed target. Recovery after a crash may verify a target.
		hooks := ops.Recovery()
		hooks.TargetHealth = nil
		if recoveryErr := tx.Recover(ctx, hooks); recoveryErr != nil {
			return recoveryErr
		}
	}
	j = tx.Journal()
	if j.Phase != app.UpdateCommitted && j.Phase != app.UpdateRestored {
		return ErrPlatform
	}
	if finishErr := ops.Finish(ctx, *j); finishErr != nil {
		return finishErr
	}
	return err // A restored old version is not reported as a successful update.
}

var requiredSnapshotFiles = []string{
	"linkgate.exe", "linkgate-tray.exe", "common.ps1", "transaction.ps1", "setup-helper.ps1",
	"install-state.json", "snapshot.json", "config.original", "token.original", "inno.json", "unins000.exe", "unins000.dat",
}

func FileDigest(filename string) (app.UpdateFile, error) {
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() {
		return app.UpdateFile{}, ErrSnapshot
	}
	file, err := os.Open(filename)
	if err != nil {
		return app.UpdateFile{}, ErrSnapshot
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || info.Size() > 256<<20 {
		return app.UpdateFile{}, ErrSnapshot
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, info.Size()+1))
	if err != nil || n != info.Size() {
		return app.UpdateFile{}, ErrSnapshot
	}
	return app.UpdateFile{Name: info.Name(), Size: n, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func Inventory(directory string) (app.UpdateSnapshot, error) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return app.UpdateSnapshot{}, ErrSnapshot
	}
	snapshot := app.UpdateSnapshot{Directory: directory, OfflineReady: true}
	for _, entry := range entries {
		if entry.IsDir() {
			return app.UpdateSnapshot{}, ErrSnapshot
		}
		f, err := FileDigest(filepath.Join(directory, entry.Name()))
		if err != nil {
			return app.UpdateSnapshot{}, err
		}
		snapshot.Files = append(snapshot.Files, f)
	}
	return snapshot, ValidateSnapshot(snapshot)
}

func ValidateSnapshot(s app.UpdateSnapshot) error {
	if !s.OfflineReady || !filepath.IsAbs(s.Directory) || len(s.Files) > 256 {
		return ErrSnapshot
	}
	found := map[string]bool{}
	for _, f := range s.Files {
		if filepath.Base(f.Name) != f.Name || strings.ContainsAny(f.Name, `/\:`) || found[f.Name] {
			return ErrSnapshot
		}
		got, err := FileDigest(filepath.Join(s.Directory, f.Name))
		if err != nil || got != f {
			return ErrSnapshot
		}
		found[f.Name] = true
	}
	for _, name := range requiredSnapshotFiles {
		if !found[name] {
			return ErrSnapshot
		}
	}
	return nil
}

// No task override, elevation verb, log pathname or unconditional launch flag.
func InnoArguments(snapshot string) ([]string, error) {
	if !filepath.IsAbs(snapshot) || strings.ContainsAny(snapshot, "\x00\r\n\"") {
		return nil, ErrSnapshot
	}
	return []string{"/SP-", "/VERYSILENT", "/SUPPRESSMSGBOXES", "/NORESTART", "/NOCANCEL", "/CURRENTUSER", "/LINKGATEUPDATE=" + snapshot}, nil
}
