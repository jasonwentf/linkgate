//go:build darwin

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"linkgate/internal/app"
)

type darwinTrayUpdateInstaller struct{}

func (darwinTrayUpdateInstaller) Channel() app.UpdateChannel { return app.UpdateMacOSManual }

func (darwinTrayUpdateInstaller) Available(s localSettings, status trayUpdateStatus) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _, err := darwinManualUpdateSource(ctx, s, status.InstallMethod)
	return err
}

func (darwinTrayUpdateInstaller) QualifiedAction(s localSettings, status trayUpdateStatus, install bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if install {
		_, err := darwinManualUpdateForTray(ctx, s, status.InstallMethod)
		return err
	}
	_, _, err := darwinManualUpdateSource(ctx, s, status.InstallMethod)
	return err
}

func (darwinTrayUpdateInstaller) Start(ctx context.Context, s localSettings, selected trayUpdateSelection) error {
	if selected.Channel != app.UpdateMacOSManual {
		return fmt.Errorf("下载的安装通道与 macOS 手工安装不匹配")
	}
	u, err := darwinManualUpdateForTray(ctx, s, selected.InstallMethod)
	if err != nil {
		return err
	}
	return u.launch(ctx, selected.TransactionID, selected.Version)
}

const darwinConfirmUpdateScript = `on run argv
	set promptTitle to item 1 of argv
	set detail to item 2 of argv
	set cancelLabel to item 3 of argv
	set installLabel to item 4 of argv
	try
		set answer to display alert promptTitle message detail as warning buttons {cancelLabel, installLabel} default button cancelLabel cancel button cancelLabel giving up after 60
		if gave up of answer is false and button returned of answer is installLabel then return "install"
		return "cancel"
	on error number -128
		return "cancel"
	end try
end run`

func darwinUpdateDialogCopy(version string, inflight int) trayDialogCopy {
	return trayDialogCopy{
		title:   trayCopy("安装 Linkgate 更新？", "Install the Linkgate Update?"),
		body:    fmt.Sprintf(trayCopy("即将安装 Linkgate v%s。安装将中断正在转发的请求（当前在途：%d）。内核健康检查失败时会恢复原安装。", "Linkgate v%s will be installed. Installation will interrupt forwarding (%d requests currently in flight). If the service fails its health check, the original installation will be restored."), version, max(0, inflight)),
		cancel:  trayCopy("取消", "Cancel"),
		confirm: trayCopy("安装更新", "Install Update"),
	}
}

func confirmDarwinTrayUpdate(ctx context.Context, selected trayUpdateSelection, inflight int) (bool, error) {
	if selected.Channel != app.UpdateMacOSManual || selected.Version == "" || !darwinUpdateID.MatchString(selected.TransactionID) {
		return false, fmt.Errorf("缺少匹配的 macOS 手工安装更新")
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	copy := darwinUpdateDialogCopy(selected.Version, inflight)
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", darwinConfirmUpdateScript, "--", copy.title, copy.body, copy.cancel, copy.confirm).Output()
	if err != nil {
		return false, fmt.Errorf("无法打开 macOS 更新确认对话框: %w", err)
	}
	switch strings.TrimSpace(string(out)) {
	case "install":
		return true, nil
	case "cancel":
		return false, nil
	default:
		return false, fmt.Errorf("无法读取 macOS 更新确认结果")
	}
}

func init() {
	platformUpdateInstaller = darwinTrayUpdateInstaller{}
	platformConfirmUpdate = confirmDarwinTrayUpdate
}
