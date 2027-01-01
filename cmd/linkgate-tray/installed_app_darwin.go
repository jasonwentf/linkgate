//go:build darwin && cgo

package main

/*
#include <stdlib.h>
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices
void linkgate_begin_launch_observation(void);
void linkgate_end_launch_observation(void);
void linkgate_tray_menu_stage(int stage);
void linkgate_panel_warning(const char *title, const char *body, const char *dismiss);
void linkgate_launch_panel_result(int result);
*/
import "C"

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
	"unsafe"

	"fyne.io/systray"
)

// Cocoa owns the main thread; the Go tray loop still owns all menu and client state.
var installedAppPanel *installedPanelRequest

func init() {
	runInstalledTray = func(t *tray) bool {
		exe, err := os.Executable()
		if err != nil || bundledKernel(exe) == "" {
			return false
		}
		exe, err = trayRealPath(exe)
		home, homeErr := os.UserHomeDir()
		if err != nil || homeErr != nil || bundledKernel(exe) == "" || !stableDarwinBundle(exe, home) {
			return false
		}
		t.appPanel = &installedPanelRequest{
			wake: make(chan struct{}, 1), now: time.Now,
			verify: verifiedDarwinAppPanelURL,
			resume: prepareDarwinAppResume,
			warnResume: func(err error) {
				C.linkgate_launch_panel_result(2)
				showDarwinWarning(darwinResumeWarningCopy(err))
			},
			open: func(url string) error {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				// No Chromium app window or explicit browser selection for Finder opens.
				err := exec.CommandContext(ctx, "/usr/bin/open", url).Run()
				if err == nil {
					C.linkgate_launch_panel_result(0)
				}
				return err
			},
			warn: func(reason panelOpenFailure) {
				switch reason {
				case panelBrowserUnavailable:
					C.linkgate_launch_panel_result(1)
				case panelBackendUnavailable:
					C.linkgate_launch_panel_result(2)
				case panelUpdateInProgress:
					C.linkgate_launch_panel_result(3)
				}
				showDarwinPanelWarning(reason)
			},
		}
		installedAppPanel = t.appPanel
		C.linkgate_begin_launch_observation()
		defer C.linkgate_end_launch_observation()
		menuFeedDone := make(chan struct{})
		defer close(menuFeedDone)
		go func() {
			for {
				select {
				case <-menuFeedDone:
					return
				case <-systray.TrayOpenedCh:
					C.linkgate_tray_menu_stage(3)
				}
			}
		}()
		systray.Run(func() {
			C.linkgate_tray_menu_stage(1)
			t.onReady()
			C.linkgate_tray_menu_stage(2)
		}, func() {})
		return true
	}
}

func verifiedDarwinAppPanelURL(t *tray) (string, error) {
	if !t.keepAuthenticated || t.activeGeneration == "" || verifyPanelTarget == nil {
		return "", errors.New("管理连接未核实")
	}
	if err := verifyPanelTarget(t); err != nil {
		return "", err
	}
	endpoint, _, err := darwinLoopbackEndpoint(t.cli.base)
	if err != nil || t.cli.base != "http://"+endpoint {
		return "", errors.New("管理地址未核实")
	}
	return t.panelURL(), nil // Original path, no token, query or fragment.
}

//export linkgate_finder_open
func linkgate_finder_open(trusted C.int) {
	installedAppPanel.requestForeground(time.Now(), trusted != 0)
}

func showDarwinPanelWarning(reason panelOpenFailure) {
	showDarwinWarning(darwinPanelWarningCopy(reason))
}

func showDarwinWarning(copy trayDialogCopy) {
	title, body, dismiss := C.CString(copy.title), C.CString(copy.body), C.CString(copy.confirm)
	defer C.free(unsafe.Pointer(title))
	defer C.free(unsafe.Pointer(body))
	defer C.free(unsafe.Pointer(dismiss))
	C.linkgate_panel_warning(title, body, dismiss)
}

func prepareDarwinAppResume(t *tray) (func(context.Context) installedPanelResumeResult, error) {
	attempt, err := productionDarwinResume(t)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) installedPanelResumeResult {
		return resumeWithDarwinDialog(ctx, attempt, confirmDarwinDialog)
	}, nil
}

func resumeWithDarwinDialog(ctx context.Context, attempt func(context.Context, *darwinResumeSnapshot) (*darwinResumeSnapshot, error), confirm func(context.Context, trayDialogCopy) (bool, error)) installedPanelResumeResult {
	return runDarwinAppResume(ctx, attempt, func(decision context.Context) bool {
		approved, err := confirm(decision, darwinResumeConfirmationCopy())
		return approved && err == nil
	})
}

func runDarwinAppResume(ctx context.Context, attempt func(context.Context, *darwinResumeSnapshot) (*darwinResumeSnapshot, error), confirm func(context.Context) bool) installedPanelResumeResult {
	inspect, cancel := context.WithTimeout(ctx, 2*time.Second)
	snapshot, err := attempt(inspect, nil)
	cancel()
	if errors.Is(err, errDarwinResumeAlreadyLoaded) {
		return installedPanelResumeResult{alreadyLoaded: true}
	}
	if err != nil {
		return installedPanelResumeResult{err: err}
	}
	decision, cancel := context.WithTimeout(ctx, 30*time.Second)
	approved := decision.Err() == nil && confirm(decision) && decision.Err() == nil
	cancel()
	if !approved || ctx.Err() != nil {
		return installedPanelResumeResult{canceled: true}
	}
	start, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err = attempt(start, snapshot)
	if errors.Is(err, errDarwinResumeAlreadyLoaded) {
		return installedPanelResumeResult{alreadyLoaded: true}
	}
	return installedPanelResumeResult{started: err == nil, err: err}
}
