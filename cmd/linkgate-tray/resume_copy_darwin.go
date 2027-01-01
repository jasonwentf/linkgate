//go:build darwin && cgo

package main

import (
	"context"
	"errors"
)

func darwinResumeConfirmationCopy() trayDialogCopy {
	return trayDialogCopy{
		title:   trayCopy("启动 Linkgate 后台并打开面板？", "Start the Linkgate Service and Open the Panel?"),
		body:    trayCopy("连接核实后会自动打开面板。", "The panel will open once the connection is verified."),
		cancel:  trayCopy("取消", "Cancel"),
		confirm: trayCopy("启动", "Start"),
	}
}

func darwinResumeWarningCopy(err error) trayDialogCopy {
	copy := trayDialogCopy{
		title:   trayCopy("未能启动 Linkgate 后台", "Couldn’t Start the Linkgate Service"),
		confirm: trayCopy("好", "OK"),
	}
	for _, reason := range []struct {
		err     error
		english string
	}{
		{errDarwinResumeOwner, "Could not verify that the registered service belongs to this Linkgate installation. Open Linkgate from its original location, or ask an administrator to check the background service."},
		{errDarwinResumeConfig, "Could not verify that the saved configuration can start. Check the configuration, then open Linkgate from Applications."},
		{errDarwinResumeUninstall, "The background service was explicitly uninstalled and won’t be reinstalled automatically. To use it again, reinstall it using the original method."},
		{errDarwinResumeDisabled, "The background service or management interface is disabled. Nothing was started. Check Login Items & Extensions in System Settings, or re-enable the management interface."},
		{errDarwinResumeBusy, "The background service is starting, updating, or changing. Wait a moment, then open Linkgate from Applications again."},
		{errDarwinResumeConflict, "An older Linkgate may still be running, or a configured port may be unavailable. Quit any manually started Linkgate or open the panel that previously worked, then try again. No programs were stopped."},
		{errDarwinResumeMissing, "No background service registration was found for this installation. If the menu offers Restore Background Service, use it; otherwise, check the original installation."},
		{errDarwinResumeChanged, "The installation or configuration changed during confirmation. The service was not started. Reopen Linkgate to confirm again."},
		{errDarwinResumeLaunch, "macOS did not confirm that the background service started. Check the menu bar status. If disconnected, try opening Linkgate again later."},
		{errDarwinTrayInstallLock, "Could not lock the installation state. The background service is changing, or the installation lock’s ownership could not be verified."},
		{context.DeadlineExceeded, "Verification of the background service timed out. Check the menu bar status and try again."},
		{context.Canceled, "The request to start the background service was canceled."},
	} {
		if errors.Is(err, reason.err) {
			switch reason.err {
			case context.DeadlineExceeded:
				copy.body = trayCopy("核验后台服务超时。请查看菜单栏状态后重试。", reason.english)
			case context.Canceled:
				copy.body = trayCopy("启动后台服务的操作已取消。", reason.english)
			default:
				copy.body = trayCopy(reason.err.Error(), reason.english)
			}
			return copy
		}
	}
	// Do not send an unexpected raw process, configuration or command error to AppKit.
	copy.body = trayCopy("未能确认后台服务可启动。请查看菜单栏状态后重试。", "Could not verify that the background service can start. Check the menu bar status and try again.")
	return copy
}
