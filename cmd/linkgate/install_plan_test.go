package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"linkgate/internal/app"
)

func TestWindowsInstallIsolation(t *testing.T) {
	exe := `C:\Linkgate\linkgate.exe`
	if err := verifyWindowsTask(nil, "sid", exe); err != nil {
		t.Fatal(err)
	}
	task := &windowsTask{UserID: "sid", Execute: `c:/linkgate/LINKGATE.EXE`, ActionCount: 1}
	if err := verifyWindowsTask(task, "sid", exe); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []windowsTask{{UserID: "other", Execute: exe, ActionCount: 1}, {UserID: "sid", Execute: `C:\Downloads\linkgate.exe`, ActionCount: 1}, {UserID: "sid", Execute: exe, ActionCount: 2}} {
		if verifyWindowsTask(&invalid, "sid", exe) == nil {
			t.Fatalf("accepted foreign task: %+v", invalid)
		}
	}
	const config = `C:\用户\custom config.yaml`
	if running, err := classifyWindowsProcesses([]windowsProcess{{PID: 1, Path: exe}}, 1, exe, config); err != nil || running {
		t.Fatal("installer counted itself")
	}
	if running, err := classifyWindowsProcesses([]windowsProcess{{PID: 2, Path: exe, ConfigPath: config}}, 1, exe, config); err != nil || !running {
		t.Fatalf("healthy-instance candidate not reusable: %v", err)
	}
	for _, process := range []windowsProcess{{PID: 2, Path: exe, ConfigPath: `C:\other.yaml`}, {PID: 2, Path: exe}, {PID: 2, Path: `C:\Downloads\linkgate.exe`, ConfigPath: config}, {PID: 2}} {
		if _, err := classifyWindowsProcesses([]windowsProcess{process}, 1, exe, config); err == nil {
			t.Fatal("foreign/different-config/inaccessible process accepted")
		}
	}
	if sameWindowsPath("", "") {
		t.Fatal("unknown executable paths must not match")
	}
}

func TestWindowsProcessOwners(t *testing.T) {
	const exe, sid = `C:\Linkgate\linkgate.exe`, "current-sid"
	for _, tt := range []struct {
		name      string
		path, sid string
		session   uint32
		s4u       bool
		wantError bool
	}{
		{"current owner and session", exe, sid, 2, false, false},
		{"known legacy S4U session", exe, sid, 0, true, false},
		{"session zero without an S4U task", exe, sid, 0, false, true},
		{"other session", exe, sid, 3, true, true},
		{"other user", exe, "foreign-sid", 2, false, true},
		{"unknown user", exe, "", 2, false, true},
		{"portable process skipped for uninstall", `C:\Portable\linkgate.exe`, "", 0, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			process := windowsProcess{Path: tt.path, OwnerSID: tt.sid, SessionID: tt.session}
			if err := verifyWindowsProcessOwners([]windowsProcess{process}, exe, sid, 2, tt.s4u); (err != nil) != tt.wantError {
				t.Fatalf("wanted error=%t, got %v", tt.wantError, err)
			}
		})
	}
}

func TestWindowsProcessConfigArguments(t *testing.T) {
	const config = `C:\用户\custom config.yaml`
	for _, args := range [][]string{{"linkgate.exe", "-config", config}, {"linkgate.exe", "-config=" + config}, {"linkgate.exe", "--config", config}, {"linkgate.exe", "-config", "old.yaml", "-config=" + config}, {"linkgate.exe"}} {
		if got := configFromWindowsArgs(args, config); got != config {
			t.Fatalf("%v: %q", args, got)
		}
	}
	for _, args := range [][]string{nil, {"linkgate.exe", "-config"}, {"linkgate.exe", "-config="}} {
		if configFromWindowsArgs(args, config) != "" {
			t.Fatal("accepted unknown/empty process config")
		}
	}
}

func TestExampleSafeFirstRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := writeExample(path); err != nil {
		t.Fatal(err)
	}
	cfg, err := app.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Groups) != 0 {
		t.Fatal("first run must not probe fake upstreams")
	}
	if cfg.Log.File != "~/.linkgate/kernel.log" {
		t.Fatalf("log file: %s", cfg.Log.File)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(before), "axonhub") || !strings.Contains(string(before), "192.0.2.1") {
		t.Fatal("non-neutral example")
	}
	if writeExample(path) == nil {
		t.Fatal("existing config overwritten")
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("config changed")
	}
}

func TestReferenceExampleDisabled(t *testing.T) {
	cfg, err := app.Load(filepath.Join("..", "..", "configs", "linkgate.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Log.File == "" {
		t.Fatal("reference logging disabled")
	}
	for _, g := range cfg.Groups {
		for _, u := range g.Upstreams {
			if u.IsEnabled() {
				t.Fatalf("placeholder %s enabled", u.Name)
			}
		}
	}
}
