package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsLegacyTaskCleanup(t *testing.T) {
	const sid, exe = "S-1-5-21-test", `C:\Linkgate\linkgate.exe`
	owned := windowsTask{UserID: sid, Execute: `c:/linkgate/LINKGATE.EXE`, ActionCount: 1}
	otherUser, otherInstall, otherActions := owned, owned, owned
	otherUser.UserID, otherInstall.Execute, otherActions.ActionCount = "different-user", `C:\Portable\linkgate.exe`, 2
	failed := errors.New("cleanup failed")
	for _, tt := range []struct {
		name     string
		task     *windowsTask
		remove   bool
		fail     error
		wantFail bool
	}{
		{name: "absent"},
		{name: "same SID and path", task: &owned, remove: true},
		{name: "stop failed", task: &owned, remove: true, fail: failed, wantFail: true},
		{name: "another SID", task: &otherUser, wantFail: true},
		{name: "another installation", task: &otherInstall, wantFail: true},
		{name: "other actions", task: &otherActions, wantFail: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := cleanupWindowsLegacyTask(tt.task, sid, exe, func(task *windowsTask) error {
				calls++
				if task != tt.task {
					t.Fatal("cleanup did not receive the verified task")
				}
				return tt.fail
			})
			if (err != nil) != tt.wantFail || (calls == 1) != tt.remove || calls > 1 || tt.fail != nil && !errors.Is(err, tt.fail) {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestWindowsStartupMigrationRequiresExplicitChoice(t *testing.T) {
	dir := t.TempDir()
	legacy := []byte("\xef\xbb\xbf" + `{"Autostart":true,"Tray":false}`)
	if err := os.WriteFile(filepath.Join(dir, "install-state.json"), legacy, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		arg         string
		wantConsent bool
	}{
		{},
		{arg: "-install-start=false"},
		{arg: "-install-tray=true", wantConsent: true},
		{arg: "-install-tray", wantConsent: true},
		{arg: "-install-autostart=true", wantConsent: true},
		{arg: "-install-autostart=false", wantConsent: true},
	} {
		t.Run(tt.arg, func(t *testing.T) {
			flags := flag.NewFlagSet("test", flag.ContinueOnError)
			flags.Bool("install", false, "")
			flags.Bool("install-tray", true, "")
			flags.Bool("install-autostart", true, "")
			flags.Bool("install-start", true, "")
			args := []string{"-install"}
			if tt.arg != "" {
				args = append(args, tt.arg)
			}
			if err := flags.Parse(args); err != nil {
				t.Fatal(err)
			}
			err := verifyWindowsStartupMigration(dir, nil, "", windowsFlagExplicit(flags, "install-tray", "install-autostart"))
			if tt.wantConsent && err != nil || !tt.wantConsent && (err == nil || !strings.Contains(err.Error(), "显式指定")) {
				t.Fatalf("consent=%t err=%v", tt.wantConsent, err)
			}
		})
	}
	if data, err := os.ReadFile(filepath.Join(dir, "install-state.json")); err != nil || string(data) != string(legacy) {
		t.Fatal("preflight changed the old state")
	}
}

func TestWindowsStartupMigrationWithoutMetadata(t *testing.T) {
	dir := t.TempDir()
	if err := verifyWindowsStartupMigration(dir, nil, "", false); err != nil {
		t.Fatalf("fresh installs accept defaults: %v", err)
	}
	task := &windowsTask{LogonTrigger: true}
	if err := verifyWindowsStartupMigration(dir, task, "", false); err == nil {
		t.Fatal("an old logon task without a tray startup entry requires an explicit choice")
	}
	if err := verifyWindowsStartupMigration(dir, task, `C:\Linkgate\linkgate-tray.exe`, false); err != nil {
		t.Fatalf("a compatible old installation accepts defaults: %v", err)
	}
}

func TestWindowsStartupSelection(t *testing.T) {
	for _, autostart := range []bool{false, true} {
		for _, tray := range []bool{false, true} {
			err := validateWindowsStartup(autostart, tray)
			if autostart && !tray {
				if err == nil || !strings.Contains(err.Error(), "内核由托盘拉起") || !strings.Contains(err.Error(), "启用托盘或取消登录自启") {
					t.Fatalf("a direct CLI request for autostart without the tray needs a clear error and a way out, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		}
	}
	if windowsTrayRegistration != "tray-supervised" {
		t.Fatal("unexpected install-state registration method")
	}
}
