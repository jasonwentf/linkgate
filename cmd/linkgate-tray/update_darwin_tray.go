//go:build darwin

package main

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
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
	set selectedVersion to item 1 of argv
	set inflightCount to item 2 of argv
	set detail to "即将安装 Linkgate v" & selectedVersion & "。安装将中断正在转发的请求（当前在途：" & inflightCount & "）。内核健康检查失败时会恢复原安装。"
	try
		set answer to display alert "安装 Linkgate 更新？" message detail as warning buttons {"取消", "安装更新"} default button "取消" cancel button "取消" giving up after 60
		if gave up of answer is false and button returned of answer is "安装更新" then return "install"
		return "cancel"
	on error number -128
		return "cancel"
	end try
end run`

func confirmDarwinTrayUpdate(ctx context.Context, selected trayUpdateSelection, inflight int) (bool, error) {
	if selected.Channel != app.UpdateMacOSManual || selected.Version == "" || !darwinUpdateID.MatchString(selected.TransactionID) {
		return false, fmt.Errorf("缺少匹配的 macOS 手工安装更新")
	}
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", darwinConfirmUpdateScript, "--", selected.Version, strconv.Itoa(max(0, inflight))).Output()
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
