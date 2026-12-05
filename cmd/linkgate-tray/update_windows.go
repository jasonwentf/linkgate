//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"linkgate/internal/app"
	"linkgate/internal/winupdate"

	"golang.org/x/sys/windows"
)

// Release builds stay fail-closed until the offline forwarding and crash gate
// has been run on Windows. A qualification build can set this with -ldflags;
// it still requires a valid signed manifest, never merely a checksum.
var windowsUpdateQualified = "false"

type windowsTrayUpdate struct{}

func (windowsTrayUpdate) Channel() app.UpdateChannel { return app.UpdateWindowsInno }

func (windowsTrayUpdate) Available(s localSettings, status trayUpdateStatus) error {
	if status.InstallMethod != "" && status.InstallMethod != "inno" || runtime.GOARCH != "amd64" ||
		s.adminOverride != "" || strings.TrimSpace(os.Getenv("LINKGATE_ADMIN")) != "" || strings.TrimSpace(os.Getenv("LINKGATE_TOKEN")) != "" {
		return winupdate.ErrIdentity
	}
	config, err := filepath.Abs(s.configPath)
	if err != nil {
		return winupdate.ErrIdentity
	}
	return winupdate.CheckAvailable(config)
}

func (windowsTrayUpdate) Ready() error {
	if windowsUpdateQualified != "true" {
		return errors.New("一键安装待 Windows 离线恢复验收；请从官方发布页手动安装")
	}
	return nil
}

func (w windowsTrayUpdate) Start(ctx context.Context, s localSettings, selection trayUpdateSelection) error {
	if err := w.Ready(); err != nil {
		return err
	}
	if err := w.Available(s, trayUpdateStatus{InstallMethod: selection.InstallMethod}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	request, err := winupdate.Prepare(ctx, s.configPath, winupdate.Selection{TransactionID: selection.TransactionID, Version: selection.Version, Channel: selection.Channel})
	if err != nil {
		return err
	}
	return winupdate.Launch(request, false)
}

func init() {
	platformUpdateInstaller = windowsTrayUpdate{}
	platformConfirmUpdate = confirmWindowsUpdate
	platformUpdateEarlyMain = windowsUpdateEarlyMain
}

func confirmWindowsUpdate(ctx context.Context, selected trayUpdateSelection, inflight int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return windowsUpdateDialog(updateConfirmationText(selected, inflight), true), nil
}

func windowsUpdateDialog(message string, confirm bool) bool {
	text, _ := windows.UTF16PtrFromString(message)
	title, _ := windows.UTF16PtrFromString("Linkgate 更新")
	flags := uintptr(0x30 | 0x10000) // warning, set foreground
	if confirm {
		flags |= 0x4 | 0x100
	} // Yes/No, default No
	code, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), flags)
	return code == 6
}

func windowsUpdateEarlyMain() bool {
	if len(os.Args) >= 2 && os.Args[1] == "-linkgate-update-helper" {
		if len(os.Args) != 3 && !(len(os.Args) == 4 && os.Args[3] == "-recover") {
			return true
		}
		recoverOnly := len(os.Args) == 4
		if !recoverOnly && windowsUpdateQualified != "true" {
			return true
		}
		state, err := winupdate.Open(os.Args[2])
		if err != nil {
			return true
		}
		executable, err := os.Executable()
		if err != nil || !winupdate.SamePath(executable, filepath.Join(filepath.Dir(state.RequestPath), "update-helper.exe")) {
			return true
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		if err = winupdate.Execute(ctx, state.Request.DataDir, state.Request.Selection, state, recoverOnly); err != nil {
			var failure *app.UpdateFailure
			if errors.As(err, &failure) && failure.Kind == "busy" {
				return true
			} // The registered helper wins the login race.
			journal, _ := app.ReadUpdateJournal(state.Request.DataDir)
			switch {
			case journal != nil && journal.Phase == app.UpdateRestored:
				windowsUpdateDialog("更新未提交。原版本及运行状态已恢复并核验。", false)
			case journal != nil && journal.Phase == app.UpdateManualRepair:
				windowsUpdateDialog("更新未完成，需要手工修复。请保留更新快照，不要重复安装。", false)
			default:
				windowsUpdateDialog("本机更新未完成。请查看托盘的更新事务状态；若托盘不可用，保留快照后手工修复。", false)
			}
		}
		return true
	}
	// Do not interfere with version/diagnostic calls or allow ordinary startup to
	// race an unfinished rollback. The helper authorizes its own target tray.
	if len(os.Args) > 1 && os.Args[1] != "-config" {
		return false
	}
	executable, exeErr := os.Executable()
	if exeErr != nil || !winupdate.SamePath(executable, filepath.Join(os.Getenv("LOCALAPPDATA"), "Linkgate", "linkgate-tray.exe")) {
		return false
	}
	request, err := winupdate.PendingRecovery()
	if err != nil {
		if executable, exeErr := os.Executable(); exeErr == nil && winupdate.SamePath(executable, filepath.Join(os.Getenv("LOCALAPPDATA"), "Linkgate", "linkgate-tray.exe")) {
			windowsUpdateDialog("无法核验待恢复的更新事务。请保留更新快照并手工检查，未启动内核。", false)
			return true
		}
		return false
	}
	if request != "" {
		_ = winupdate.Launch(request, true)
		return true
	}
	return false
}
