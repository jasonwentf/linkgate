//go:build darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"linkgate/internal/app"

	"golang.org/x/sys/unix"
)

const (
	darwinUpdateMetadata = "macos.json"
	darwinSignedPrefix   = "signed-"
)

var darwinUpdateBinaries = []string{"linkgate", "linkgate-tray"}

type darwinUpdateSnapshotMetadata struct {
	TokenSHA256 string
	AdminBase   string
	Modes       map[string]os.FileMode
}

type darwinUpdateComponentFile struct {
	name, destination string
	optional          bool
}

func (u *darwinManualUpdate) files() []darwinUpdateComponentFile {
	return []darwinUpdateComponentFile{
		{"linkgate", u.binary("linkgate"), false},
		{"linkgate-tray", u.binary("linkgate-tray"), false},
		{"kernel.plist", u.plist(u.kernelLabel), false},
		{"tray.plist", u.plist(u.trayLabel), false},
		{"install-state", u.marker(), true},
		{"config.yaml", u.config, false},
	}
}

func (u *darwinManualUpdate) probe(expected darwinUpdateRuntime) (app.UpdateHealthProbe, error) {
	probe, err := app.NewUpdateAdminHealthProbe(u.base, u.token, func(ctx context.Context) (app.UpdateHealthObservation, error) {
		var obs app.UpdateHealthObservation
		state, err := u.inspect(ctx)
		if err != nil || state.kernel != expected.kernel || state.tray != expected.tray {
			return obs, fmt.Errorf("探测期间 LaunchAgent 状态变化")
		}
		if err := u.checkListener(ctx, state.kernel); err != nil {
			return obs, err
		}
		obs.ConfigSHA256, _, err = darwinUpdateDigest(u.config)
		obs.Process, obs.Components = state.kernel, state.components()
		return obs, err
	})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (app.UpdateHealthObservation, error) {
		if err := u.checkListener(ctx, expected.kernel); err != nil {
			return app.UpdateHealthObservation{}, err
		}
		return probe(ctx)
	}, nil
}

func (u *darwinManualUpdate) baseline(ctx context.Context, state darwinUpdateRuntime) (app.UpdateBaseline, error) {
	var b app.UpdateBaseline
	if state.kernel.PID == 0 {
		return b, fmt.Errorf("原手工内核未运行，不能建立更新基线")
	}
	if marker, err := darwinUpdateOpen(u.marker()); err == nil {
		status, readErr := io.ReadAll(io.LimitReader(marker, 128))
		marker.Close()
		if readErr != nil || strings.TrimSpace(string(status)) != "installed" {
			return b, fmt.Errorf("安装状态不允许自动更新")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return b, err
	}
	probe, err := u.probe(state)
	if err != nil {
		return b, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	obs, err := probe(ctx)
	if err != nil {
		return b, fmt.Errorf("原内核健康核验失败: %w", err)
	}
	if !obs.Authenticated || obs.ConfigPath != u.config || obs.Version == "" {
		return b, fmt.Errorf("原令牌、内核版本、进程或运行配置无法核验")
	}
	digest, _, err := darwinUpdateDigest(u.binary("linkgate"))
	if err != nil {
		return b, err
	}
	return app.UpdateBaseline{Channel: app.UpdateMacOSManual, Version: obs.Version, ProgramSHA256: digest, Process: state.kernel,
		ConfigPath: u.config, ConfigSHA256: obs.ConfigSHA256, LaunchMethod: darwinUpdateMethod, Components: state.components(), Healthy: true}, nil
}

func (u *darwinManualUpdate) snapshot(ctx context.Context, tx *app.UpdateTransaction, b app.UpdateBaseline, verified app.VerifiedUpdate) error {
	dir, err := tx.NewSnapshotDirectory()
	if err != nil {
		return err
	}
	metadata := darwinUpdateSnapshotMetadata{TokenSHA256: darwinUpdateTokenHash(u.token), AdminBase: u.base, Modes: make(map[string]os.FileMode)}
	snapshot := app.UpdateSnapshot{Directory: dir, OfflineReady: true}
	for _, entry := range u.files() {
		info, err := darwinUpdateRegular(entry.destination, false)
		if entry.optional && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		path := filepath.Join(dir, entry.name)
		if err := darwinUpdateCopy(entry.destination, path, 0o600); err != nil {
			return err
		}
		sum, size, err := darwinUpdateDigest(path)
		if err != nil {
			return err
		}
		if (entry.name == "linkgate" && sum != b.ProgramSHA256) || (entry.name == "config.yaml" && sum != b.ConfigSHA256) {
			return fmt.Errorf("建立快照时原内核或配置已变化")
		}
		metadata.Modes[entry.name] = info.Mode().Perm()
		snapshot.Files = append(snapshot.Files, app.UpdateFile{Name: entry.name, SHA256: sum, Size: size})
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, darwinUpdateMetadata)
	if err := darwinUpdateWrite(path, bytes.NewReader(data), 0o600); err != nil {
		return err
	}
	sum, size, err := darwinUpdateDigest(path)
	if err != nil {
		return err
	}
	snapshot.Files = append(snapshot.Files, app.UpdateFile{Name: darwinUpdateMetadata, SHA256: sum, Size: size})
	// Signing changes the bytes. Pin signed copies in the same durable snapshot
	// as the originals before any installed file can be replaced.
	for _, file := range verified.Files {
		if !slices.Contains(darwinUpdateBinaries, file.Name) {
			continue
		}
		name := darwinSignedPrefix + file.Name
		path := filepath.Join(dir, name)
		if err := darwinUpdateCopy(filepath.Join(verified.Directory, file.Name), path, 0o600, file); err != nil {
			return err
		}
		if _, err := u.command(ctx, "/usr/bin/codesign", "-s", "-", "--force", "--identifier", file.Name, path); err != nil {
			return fmt.Errorf("%s 临时签名失败: %w", file.Name, err)
		}
		sum, size, err := darwinUpdateDigest(path)
		if err != nil {
			return err
		}
		snapshot.Files = append(snapshot.Files, app.UpdateFile{Name: name, SHA256: sum, Size: size})
	}
	return tx.SnapshotReady(b, snapshot)
}

func (u *darwinManualUpdate) snapshotFor(j app.UpdateJournal) (darwinUpdateSnapshotMetadata, map[string]app.UpdateFile, error) {
	var m darwinUpdateSnapshotMetadata
	if j.Baseline == nil || j.Baseline.LaunchMethod != darwinUpdateMethod || j.Baseline.ConfigPath != u.config ||
		j.Baseline.Process.Executable != u.binary("linkgate") || j.Snapshot == nil ||
		filepath.Dir(j.Snapshot.Directory) != filepath.Join(u.dataDir, "updates") || !strings.HasPrefix(filepath.Base(j.Snapshot.Directory), "snapshot-") {
		return m, nil, fmt.Errorf("更新快照与当前安装不匹配")
	}
	files := make(map[string]app.UpdateFile)
	for _, f := range j.Snapshot.Files {
		files[f.Name] = f
	}
	meta, ok := files[darwinUpdateMetadata]
	if !ok || meta.Size <= 0 || meta.Size > 4096 {
		return m, nil, fmt.Errorf("更新快照缺少安装元数据")
	}
	f, err := darwinUpdateOpen(filepath.Join(j.Snapshot.Directory, darwinUpdateMetadata))
	if err != nil {
		return m, nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	f.Close()
	if err != nil || darwinUpdateTokenHash(string(data)) != meta.SHA256 || int64(len(data)) != meta.Size ||
		json.Unmarshal(data, &m) != nil || m.TokenSHA256 != darwinUpdateTokenHash(u.token) || m.AdminBase != u.base {
		return m, nil, fmt.Errorf("原管理令牌、端口或快照发生变化，需要人工修复")
	}
	if files["linkgate"].SHA256 != j.Baseline.ProgramSHA256 || files["config.yaml"].SHA256 != j.Baseline.ConfigSHA256 {
		return m, nil, fmt.Errorf("快照摘要与原内核或原配置不匹配")
	}
	for _, entry := range u.files() {
		_, present := files[entry.name]
		mode, modePresent := m.Modes[entry.name]
		if present != modePresent || (!entry.optional && !present) || mode & ^os.FileMode(0o755) != 0 {
			return m, nil, fmt.Errorf("更新快照缺少完整的安装文件和权限")
		}
	}
	return m, files, nil
}

// Do not overwrite an out-of-band install/config change. A normal interrupted
// update can only leave a mix of the two known binaries and unchanged metadata.
func (u *darwinManualUpdate) observeFiles(j app.UpdateJournal) (bool, error) {
	m, old, err := u.snapshotFor(j)
	if err != nil {
		return false, err
	}
	verified := make(map[string]app.UpdateFile)
	for _, f := range j.Verified.Files {
		if signed, ok := old[darwinSignedPrefix+f.Name]; ok {
			verified[f.Name] = signed
		} else {
			// Older in-flight updates installed the release bytes as-is.
			verified[f.Name] = f
		}
	}
	original := true
	for _, entry := range u.files() {
		want, present := old[entry.name]
		info, err := darwinUpdateRegular(entry.destination, false)
		if !present && entry.optional && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !present || info.Mode().Perm() != m.Modes[entry.name] {
			return false, fmt.Errorf("安装文件或其权限已变化，需要人工检查")
		}
		sum, size, err := darwinUpdateDigest(entry.destination)
		if err != nil {
			return false, err
		}
		if sum == want.SHA256 && size == want.Size {
			continue
		}
		if target, ok := verified[entry.name]; ok && slices.Contains(darwinUpdateBinaries, entry.name) && sum == target.SHA256 && size == target.Size {
			original = false
			continue
		}
		return false, fmt.Errorf("配置或安装文件已被外部修改，需要人工检查")
	}
	return original, nil
}

func (u *darwinManualUpdate) recover(ctx context.Context, tx *app.UpdateTransaction) error {
	hooks := u.recoveryHooks()
	observe, restore := hooks.Observe, hooks.Restore
	var detail error
	hooks.Observe = func(ctx context.Context, j app.UpdateJournal) (app.UpdateRecoveryObservation, error) {
		observation, err := observe(ctx, j)
		detail = err
		return observation, err
	}
	hooks.Restore = func(ctx context.Context, j app.UpdateJournal) error {
		detail = restore(ctx, j)
		return detail
	}
	err := tx.Recover(ctx, hooks)
	if err != nil {
		if j := tx.Journal(); j != nil && j.Phase == app.UpdateManualRepair && j.Failure != "" {
			return fmt.Errorf("%w (%s)", errors.Join(err, detail), j.Failure)
		}
	}
	return err
}

func (u *darwinManualUpdate) recoveryHooks() app.UpdateRecoveryHooks {
	return app.UpdateRecoveryHooks{
		Observe: func(ctx context.Context, j app.UpdateJournal) (app.UpdateRecoveryObservation, error) {
			var o app.UpdateRecoveryObservation
			var err error
			o.OriginalFiles, err = u.observeFiles(j)
			if err != nil {
				return o, err
			}
			state, err := u.inspect(ctx)
			if err != nil {
				return o, err
			}
			if !o.OriginalFiles || !slices.Equal(state.components(), j.Baseline.Components) {
				return o, nil
			}
			probe, err := u.probe(state)
			if err != nil {
				return o, err
			}
			o.OriginalRuntime = darwinCheckRollbackHealth(ctx, *j.Baseline, state, probe) == nil
			return o, nil
		},
		Restore: u.restore,
	}
}

// The prior locally installed version can be a prerelease. The core's commit
// gate only accepts a stable version; rollback instead requires the exact old
// version already authenticated and journaled as the baseline.
func darwinCheckRollbackHealth(ctx context.Context, b app.UpdateBaseline, state darwinUpdateRuntime, probe app.UpdateHealthProbe) error {
	ctx, cancel := context.WithTimeout(ctx, app.UpdateHealthBudget)
	defer cancel()
	for consecutive := 0; ; {
		attempt, finish := context.WithTimeout(ctx, 2*time.Second)
		o, err := probe(attempt)
		valid := attempt.Err() == nil && err == nil && o.Authenticated && o.Version == b.Version &&
			o.ConfigPath == b.ConfigPath && o.ConfigSHA256 == b.ConfigSHA256 && o.Process == state.kernel &&
			o.Process.Owner == b.Process.Owner && o.Process.Executable == b.Process.Executable && slices.Equal(o.Components, b.Components)
		finish()
		if valid {
			consecutive++
			if consecutive == app.UpdateHealthSuccesses {
				return nil
			}
		} else {
			consecutive = 0
		}
		if err := darwinUpdateWait(ctx, time.Second); err != nil {
			return err
		}
	}
}

func (u *darwinManualUpdate) restore(ctx context.Context, j app.UpdateJournal) error {
	m, files, err := u.snapshotFor(j)
	if err != nil {
		return err
	}
	if _, err := u.observeFiles(j); err != nil {
		return err
	}
	state, err := u.inspect(ctx)
	if err != nil {
		return err
	}
	if err := u.stop(ctx, state); err != nil {
		return fmt.Errorf("停止待恢复服务失败: %w", err)
	}
	for _, entry := range u.files() {
		_, present := files[entry.name]
		// The updater does not write configuration, nor overwrite a user's
		// post-snapshot edits. The copy is available for deliberate repair.
		if !present || entry.name == "config.yaml" {
			continue
		}
		if err := darwinUpdateCopy(filepath.Join(j.Snapshot.Directory, entry.name), entry.destination, m.Modes[entry.name], files[entry.name]); err != nil {
			return err
		}
	}
	if err := u.bootstrap(ctx, u.kernelLabel); err != nil {
		return fmt.Errorf("启动原内核失败: %w", err)
	}
	ready, cancel := context.WithTimeout(ctx, app.UpdateHealthBudget)
	defer cancel()
	kernelPlist, err := u.readPlist(u.plist(u.kernelLabel))
	if err != nil {
		return err
	}
	kernel, err := u.waitComponent(ready, u.kernelLabel, kernelPlist)
	if err != nil {
		return err
	}
	beforeTray := darwinUpdateRuntime{kernel: kernel, kernelLoaded: true}
	expected := *j.Baseline
	expected.Components = beforeTray.components()
	probe, err := u.probe(beforeTray)
	if err != nil {
		return err
	}
	if err := darwinCheckRollbackHealth(ready, expected, beforeTray, probe); err != nil {
		return fmt.Errorf("恢复后原内核未通过健康核验: %w", err)
	}
	return u.startTray(ready, *j.Baseline)
}

func (u *darwinManualUpdate) startTray(ctx context.Context, baseline app.UpdateBaseline) error {
	if !slices.Contains(baseline.Components, app.UpdateComponentState{Name: "tray", Running: true}) {
		return nil
	}
	if err := u.bootstrap(ctx, u.trayLabel); err != nil {
		return err
	}
	p, err := u.readPlist(u.plist(u.trayLabel))
	if err != nil {
		return err
	}
	_, err = u.waitComponent(ctx, u.trayLabel, p)
	return err
}

func (u *darwinManualUpdate) execute(ctx context.Context, id string, recoverOnly bool) error {
	if err := u.gui(ctx); err != nil {
		return err
	}
	tx, err := app.OpenUpdateTransaction(u.dataDir, nil)
	if err != nil {
		return err
	}
	defer tx.Close()
	j := tx.Journal()
	if j == nil || (id != "" && id != j.ID) || !darwinUpdateCandidate(j.Verified.Candidate) {
		return fmt.Errorf("没有匹配的 macOS 手工更新事务")
	}
	if j.Phase == app.UpdateCommitted || j.Phase == app.UpdateRestored || j.Phase == app.UpdateManualRepair {
		return u.recover(ctx, tx)
	}
	if _, err := darwinUpdateOwned(u.agentDir, true); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(u.agentDir, "."+u.kernelLabel+".install-lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("另一个操作正在修改安装: %w", err)
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	if j.Phase != app.UpdateVerified || recoverOnly {
		return u.recover(ctx, tx)
	}
	verified, err := tx.Verified()
	if err != nil {
		return err
	}
	state, err := u.inspect(ctx)
	if err != nil {
		return err
	}
	baseline, err := u.baseline(ctx, state)
	if err != nil {
		return err
	}
	if err := u.snapshot(ctx, tx, baseline, verified); err != nil {
		return err
	}
	j = tx.Journal()
	if original, err := u.observeFiles(*j); err != nil || !original {
		return u.recover(ctx, tx)
	}
	check, err := u.inspect(ctx)
	if err != nil || check != state {
		return u.recover(ctx, tx)
	}
	if err := tx.StartSwitch(); err != nil {
		return err
	}
	if err := u.switchInstall(ctx, tx, *j, state); err != nil {
		// Verification and recovery have distinct budgets. A timeout in the
		// first one must not prevent the one offline recovery attempt.
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		defer cancel()
		if restoreErr := u.recover(recovery, tx); restoreErr != nil {
			return errors.Join(err, restoreErr)
		}
		return fmt.Errorf("更新未完成，已恢复并验证原安装: %w", err)
	}
	return nil
}

func (u *darwinManualUpdate) switchInstall(ctx context.Context, tx *app.UpdateTransaction, j app.UpdateJournal, current darwinUpdateRuntime) error {
	m, files, err := u.snapshotFor(j)
	if err != nil {
		return err
	}
	for _, name := range darwinUpdateBinaries {
		if _, ok := files[darwinSignedPrefix+name]; !ok {
			return fmt.Errorf("更新快照缺少已签名的 %s", name)
		}
	}
	if err := u.stop(ctx, current); err != nil {
		return err
	}
	for _, name := range darwinUpdateBinaries {
		file := files[darwinSignedPrefix+name]
		if err := darwinUpdateCopy(filepath.Join(j.Snapshot.Directory, file.Name), u.binary(name), m.Modes[name], file); err != nil {
			return err
		}
	}
	for _, name := range darwinUpdateBinaries {
		if _, err := u.command(ctx, "/usr/bin/codesign", "-v", "--strict", u.binary(name)); err != nil {
			return fmt.Errorf("%s 安装签名核验失败: %w", name, err)
		}
	}
	if err := tx.StartVerification(); err != nil {
		return err
	}
	if err := u.bootstrap(ctx, u.kernelLabel); err != nil {
		return err
	}
	health, cancel := context.WithTimeout(ctx, app.UpdateHealthBudget)
	defer cancel()
	p, err := u.readPlist(u.plist(u.kernelLabel))
	if err != nil {
		return err
	}
	kernel, err := u.waitComponent(health, u.kernelLabel, p)
	if err != nil {
		return err
	}
	newState := darwinUpdateRuntime{kernel: kernel, kernelLoaded: true}
	expect := app.UpdateHealthExpectation{Version: j.Verified.Candidate.Version, ConfigPath: u.config,
		ConfigSHA256: j.Baseline.ConfigSHA256, Process: kernel, Components: newState.components()}
	probe, err := u.probe(newState)
	if err != nil {
		return err
	}
	if err := app.CheckUpdateHealth(health, expect, probe); err != nil {
		return err
	}
	if err := u.startTray(health, *j.Baseline); err != nil {
		return err
	}
	newState, err = u.inspect(health)
	if err != nil || newState.kernel != kernel || !slices.Equal(newState.components(), j.Baseline.Components) {
		return fmt.Errorf("提交前的内核或托盘已变化")
	}
	for _, name := range darwinUpdateBinaries {
		file := files[darwinSignedPrefix+name]
		sum, size, err := darwinUpdateDigest(u.binary(name))
		if err != nil || sum != file.SHA256 || size != file.Size {
			return fmt.Errorf("提交前的安装文件与已核验签名的副本不匹配")
		}
	}
	expect.Components = newState.components()
	probe, err = u.probe(newState)
	if err != nil {
		return err
	}
	return tx.Commit(health, expect, probe)
}
