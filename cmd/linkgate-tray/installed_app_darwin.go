//go:build darwin && cgo

package main

/*
#include <stdlib.h>
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices
void linkgate_run_app(void);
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
var installedAppStart func()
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
		start, end := systray.RunWithExternalLoop(t.onReady, func() {})
		installedAppStart = start
		C.linkgate_run_app()
		end()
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

//export linkgate_app_started
func linkgate_app_started() { installedAppStart() }

//export linkgate_finder_open
func linkgate_finder_open() { installedAppPanel.request(time.Now()) }

func showDarwinPanelWarning(reason panelOpenFailure) {
	copy := darwinPanelWarningCopy(reason)
	title, body, dismiss := C.CString(copy.title), C.CString(copy.body), C.CString(copy.confirm)
	defer C.free(unsafe.Pointer(title))
	defer C.free(unsafe.Pointer(body))
	defer C.free(unsafe.Pointer(dismiss))
	C.linkgate_panel_warning(title, body, dismiss)
}
