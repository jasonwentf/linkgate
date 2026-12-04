//go:build darwin || windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReinstallGuidanceKeepsFullCommandOutsideMenuTitle(t *testing.T) {
	command := "'/Applications/Linkgate Long Name.app/Contents/MacOS/linkgate' -install -config '/example/configuration directory/custom config.yaml'"
	guidance := "已卸载；如需重装，请在终端运行：" + command
	message := "未连接：" + shortErr(errors.New(guidance))
	if message != "未连接："+guidance || !strings.Contains(message, command) {
		t.Fatalf("reinstall command was shortened before rendering: %q", message)
	}
	if title := truncate(message, 60); len([]rune(title)) > 60 || title == message {
		t.Fatal("menu title should remain bounded independently of its tooltip")
	}
	tt := &tray{}
	tt.setRestoreNotice(message)
	if tt.restoreNotice != message {
		t.Fatal("status line lost the full reinstall command")
	}
}

func TestRestoreAvailabilityRequiresDisconnectedUsableConfig(t *testing.T) {
	old := canRestoreKernel
	t.Cleanup(func() { canRestoreKernel = old })
	checks := 0
	canRestoreKernel = func(*tray) (bool, error) { checks++; return true, nil }
	tt := &tray{}
	if tt.restoreAvailable(false) || checks != 0 {
		t.Fatal("connected restore exposed")
	}
	tt.settings.configErr = errors.New("invalid config")
	if tt.restoreAvailable(true) || checks != 0 {
		t.Fatal("unusable config exposed restore")
	}
	tt.settings.configErr = nil
	tt.settings.adminDisabled = true
	if tt.restoreAvailable(true) || checks != 0 {
		t.Fatal("disabled admin exposed restore")
	}
	tt.settings.adminDisabled = false
	if !tt.restoreAvailable(true) || checks != 1 {
		t.Fatal("eligible restore hidden")
	}
	canRestoreKernel = func(*tray) (bool, error) { return true, errors.New("launchd domain invalid") }
	if tt.restoreAvailable(true) {
		t.Fatal("domain errors exposed restore")
	}
}

func TestRestoreFeedbackPersistsAcrossSettingsAndAvailabilityPolls(t *testing.T) {
	oldRestore, oldAvailable := restoreKernel, canRestoreKernel
	t.Cleanup(func() { restoreKernel, canRestoreKernel = oldRestore, oldAvailable })
	t.Setenv("LINKGATE_TOKEN", "temporary-test-token")
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, []byte("admin: {}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, outcome := range []string{"success", "failure", "registered"} {
		t.Run(outcome, func(t *testing.T) {
			attempts := 0
			restoreKernel = func(*tray) (bool, error) {
				attempts++
				if outcome == "failure" {
					return false, errors.New("ownership changed")
				}
				return outcome == "success", nil
			}
			tt := newTray(localSettings{configPath: config})
			tt.restoreBackgroundService()
			want := map[string]string{"success": "恢复成功", "failure": "恢复失败", "registered": "无需恢复"}[outcome]
			if !strings.Contains(tt.restoreNotice, want) || attempts != 1 {
				t.Fatal(tt.restoreNotice)
			}
			notice := tt.restoreNotice
			canRestoreKernel = func(*tray) (bool, error) { return false, nil }
			for i := 0; i < 5; i++ {
				tt.reloadLocalSettings()
				_ = tt.restoreAvailable(i%2 == 0)
				if tt.restoreNotice != notice {
					t.Fatal("poll overwrote restore result")
				}
			}
			tt.restoreBackgroundService()
			if attempts != 2 {
				t.Fatal("subsequent click skipped revalidation")
			}
		})
	}
}
