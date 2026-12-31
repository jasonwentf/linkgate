//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/windows"
)

const installerArchiveName = "installer-archive"
const installerArchiveSeal = "owner.json"

var installerSnapshotName = regexp.MustCompile(`^setup-[0-9]{8}-[0-9]{6}-[0-9]{3}(?:-next)*$`)
var installerReplacedDir = regexp.MustCompile(`^replaced-[a-f0-9]{32}$`)
var installerReplacedShortcut = regexp.MustCompile(`^replaced-tray-[a-f0-9]{32}\.lnk$`)

type installerArchiveOwner struct{ SID, Root, Stamp string }

type uninstallArchive struct {
	root   *checkedRoot
	base   string
	items  []string
	owner  installerArchiveOwner
	config string
}

func (a *uninstallArchive) close() { a.root.close() }

func checkedInstallerObject(path string, user *windows.SID, directory bool) error {
	h, _, err := openInstallerPath(path, windows.READ_CONTROL, directory)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return checkInstallerACL(h, user, installerLeaf)
}

func readInstallerJSON(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return err
	}
	if len(data) > 65536 {
		return fmt.Errorf("安装器状态文件过大")
	}
	return json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), value)
}

func (r *checkedRoot) archiveOwner() installerArchiveOwner {
	return installerArchiveOwner{r.user.String(), r.path, r.stamp}
}

func sameArchiveOwner(actual, expected installerArchiveOwner) bool {
	return actual.SID == expected.SID && sameWindowsPath(actual.Root, expected.Root) &&
		actual.Stamp != "" && strings.EqualFold(actual.Stamp, expected.Stamp)
}

func (r *checkedRoot) verifyArchiveBucket() error {
	base := filepath.Join(r.path, installerArchiveName)
	if err := checkedInstallerObject(base, r.user, true); err != nil {
		return err
	}
	seal := filepath.Join(base, installerArchiveSeal)
	if err := checkedInstallerObject(seal, r.user, false); err != nil {
		return err
	}
	var owner installerArchiveOwner
	if err := readInstallerJSON(seal, &owner); err != nil || !sameArchiveOwner(owner, r.archiveOwner()) {
		return fmt.Errorf("安装归档不属于当前用户与原目录，保留原内容并拒绝接管")
	}
	return nil
}

func isSnapshotProgramFile(name, uninstaller string) bool {
	dir, known := customInstallerEntries[name]
	return known && !dir || uninstallerCompanion(uninstaller, name) || name == "update.ps1" || name == "update.bat" || name == "check-update.bat"
}

func classifySnapshotEntry(name, uninstaller string, nested bool) (dir, accepted bool) {
	if isSnapshotProgramFile(name, uninstaller) {
		return false, true
	}
	if nested {
		return false, false
	}
	switch name {
	case "snapshot.json", "tray.lnk", "paused-tray.lnk", "task.xml", "mutation.txt", "restore-attempted.txt", "restored.txt", "retired-update.ps1", "retired-update.bat", "retired-check-update.bat":
		return false, true
	}
	if installerReplacedDir.MatchString(name) {
		return true, true
	}
	if installerReplacedShortcut.MatchString(name) {
		return false, true
	}
	return false, false
}

func (r *checkedRoot) verifySnapshotFiles(path, uninstaller string, nested bool) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		dir, allowed := classifySnapshotEntry(strings.ToLower(entry.Name()), uninstaller, nested)
		if !allowed {
			return fmt.Errorf("快照包含未登记文件；未归档，用户数据保持原位")
		}
		child := filepath.Join(path, entry.Name())
		if err := checkedInstallerObject(child, r.user, dir); err != nil {
			return err
		}
		if dir {
			if err := r.verifySnapshotFiles(child, uninstaller, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *checkedRoot) verifySnapshotForArchive(path string) error {
	if !installerSnapshotName.MatchString(filepath.Base(path)) {
		return fmt.Errorf("备份目录包含未登记项目")
	}
	if err := checkedInstallerObject(path, r.user, true); err != nil {
		return err
	}
	manifest := filepath.Join(path, "snapshot.json")
	if err := checkedInstallerObject(manifest, r.user, false); err != nil {
		return err
	}
	var state struct {
		SID, InstallDir, RootStamp, UninstallerBase string
		Files, Present                              []string
	}
	if err := readInstallerJSON(manifest, &state); err != nil {
		return err
	}
	if state.UninstallerBase == "" {
		state.UninstallerBase = "unins000"
	} // v1/v2 snapshots.
	if !innoUninstallerBase.MatchString(state.UninstallerBase) {
		return fmt.Errorf("快照卸载文件名无效")
	}
	if err := r.verifySnapshotFiles(path, state.UninstallerBase, false); err != nil {
		return err
	}
	if state.SID != r.user.String() || !sameWindowsPath(state.InstallDir, r.path) ||
		state.RootStamp != "" && !strings.EqualFold(state.RootStamp, r.stamp) {
		return fmt.Errorf("快照与此用户、原目录或卷身份不一致，不归档")
	}
	if len(state.Files) == 0 {
		return fmt.Errorf("快照缺少安装文件清单")
	}
	for _, name := range append(state.Files, state.Present...) {
		if !isSnapshotProgramFile(strings.ToLower(name), state.UninstallerBase) {
			return fmt.Errorf("快照清单包含用户数据或未知文件")
		}
	}
	return nil
}

func (r *checkedRoot) verifySnapshotBucket(backup string) error {
	if err := checkedInstallerObject(backup, r.user, true); err != nil {
		return err
	}
	entries, err := os.ReadDir(backup)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := r.verifySnapshotForArchive(filepath.Join(backup, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (r *checkedRoot) verifyArchiveState(config string) error {
	if err := checkedInstallerObject(filepath.Join(r.path, "install-state.json"), r.user, false); err != nil {
		return err
	}
	state, err := readWindowsInstallMetadata(r.path)
	if err != nil || state == nil || !sameWindowsPath(state.Config, config) || state.Tray == nil || state.Autostart == nil {
		return fmt.Errorf("卸载元数据缺失或归属不明，不归档")
	}
	return nil
}

func planUninstallArchive(dir, config string) (*uninstallArchive, error) {
	reg, err := readInstallerRegistration()
	if err != nil {
		return nil, err
	}
	if !sameWindowsPath(reg.root, dir) {
		return nil, fmt.Errorf("卸载归档仅限已登记的本用户向导安装")
	}
	if _, err := cleanInstallerRoot(dir); err != nil {
		return nil, err
	}
	r, err := inspectCustomRoot(dir)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			r.close()
		}
	}()
	if r.missing || reg.stamp != "" && !strings.EqualFold(reg.stamp, r.stamp) {
		return nil, fmt.Errorf("卸载归档的原卷或根身份不一致")
	}
	statePath := filepath.Join(dir, "install-state.json")
	if err := r.verifyArchiveState(config); err != nil {
		return nil, err
	}
	base := filepath.Join(dir, installerArchiveName)
	if _, err := os.Lstat(base); err == nil {
		if err := r.verifyArchiveBucket(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	a := &uninstallArchive{root: r, base: base, owner: r.archiveOwner(), config: config}
	backup := filepath.Join(dir, "backups")
	if _, err := os.Lstat(backup); err == nil {
		if err := r.verifySnapshotBucket(backup); err != nil {
			return nil, err
		}
		a.items = append(a.items, backup)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	a.items = append(a.items, statePath)
	ok = true
	return a, nil
}

func (a *uninstallArchive) move() error {
	if _, err := os.Lstat(a.base); errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(a.base, 0700); err != nil {
			return err
		}
		data, err := json.Marshal(a.owner)
		if err != nil {
			return err
		}
		seal, err := os.OpenFile(filepath.Join(a.base, installerArchiveSeal), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, writeErr := seal.Write(data)
		syncErr, closeErr := seal.Sync(), seal.Close()
		if err := errors.Join(writeErr, syncErr, closeErr); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := a.root.verifyArchiveBucket(); err != nil {
		return err
	}
	dest, err := os.MkdirTemp(a.base, "uninstall-")
	if err != nil {
		return err
	}
	for _, source := range a.items {
		if filepath.Base(source) == "backups" {
			if err := a.root.verifySnapshotBucket(source); err != nil {
				return err
			}
		} else if err := a.root.verifyArchiveState(a.config); err != nil {
			return err
		}
		from, err := windows.UTF16PtrFromString(source)
		if err != nil {
			return err
		}
		to, err := windows.UTF16PtrFromString(filepath.Join(dest, filepath.Base(source)))
		if err != nil {
			return err
		}
		// Same volume, no replacement and no cross-volume copy/delete fallback.
		if err := windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH); err != nil {
			return fmt.Errorf("安装残留未完全归档；请保留原目录与归档，不要覆盖重装：%w", err)
		}
	}
	return nil
}
