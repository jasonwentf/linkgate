//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in OS integration: private paths, a fresh label, no listeners. Never
// register or query the production label or execute a production binary.
func TestCaskLaunchdLifecycle(t *testing.T) {
	if os.Getenv("LINKGATE_TEST_LAUNCHD") != "1" {
		t.Skip("requires a macOS GUI launchd domain")
	}
	f := newDarwinInstallFixture(t, false)
	label := fmt.Sprintf("dev.linkgate.cask-test.%d.%d", os.Getpid(), time.Now().UnixNano())
	plist := filepath.Join(f.agents, label+".plist")
	state := filepath.Join(filepath.Dir(f.config), "."+label+".install-state")
	for path, data := range map[string]string{f.binary: "#!/bin/sh\ncase \"$3\" in -check) exit 0;; esac\nexec /bin/sleep 120\n", f.config: "fixture"} {
		if err := os.WriteFile(path, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	ops := f.ops
	ops.command = runDarwinCommand
	ops.query = func(l string) (darwinAgentIdentity, bool, error) {
		if l != label {
			t.Fatal("unexpected label")
		}
		return queryDarwinAgent(l, runDarwinCommand)
	}
	run := func(binary string, uninstall bool) error {
		return installDarwinAgent(f.config, binary, f.home, label, f.agents, uninstall, ops)
	}
	pid := func() int {
		t.Helper()
		for i := 0; i < 50; i++ {
			j, loaded, err := ops.query(label)
			if err != nil {
				t.Fatal(err)
			}
			if loaded && j.PID > 0 {
				return j.PID
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("test job did not start")
		return 0
	}
	if err := run(f.binary, false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = runDarwinCommand("/bin/launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), label))
	})
	original := pid()
	ops.packageDetach = true
	if err := run(filepath.Join(f.home, "other.app/Contents/MacOS/linkgate"), true); err == nil || pid() != original {
		t.Fatal("same-label service changed owners")
	}
	if _, err := os.Stat(plist); err != nil {
		t.Fatal(err)
	}
	if err := run(f.binary, true); err != nil {
		t.Fatal(err)
	}
	if _, loaded, err := ops.query(label); err != nil || loaded {
		t.Fatal("owned job still loaded", err)
	}
	if _, err := os.Stat(plist); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("plist still present", err)
	}
	if b, err := os.ReadFile(state); err != nil || string(b) != "installed\n" {
		t.Fatal("package detach changed marker")
	}
	ops.packageDetach = false
	ops.restoreMissing = true
	if err := run(f.binary, false); err != nil {
		t.Fatal(err)
	}
	pid()
	ops.restoreMissing = false
	if err := run(f.binary, true); err != nil {
		t.Fatal(err)
	}
	ops.restoreMissing = true
	if err := run(f.binary, false); err == nil {
		t.Fatal("revived explicit uninstall")
	}
	ops.restoreMissing = false
	if err := run(f.binary, false); err != nil {
		t.Fatal("explicit reinstall:", err)
	}
	pid()
	if b, err := os.ReadFile(state); err != nil || string(b) != "installed\n" {
		t.Fatal("explicit reinstall did not supersede uninstall intent")
	}
	if b, err := os.ReadFile(f.config); err != nil || string(b) != "fixture" {
		t.Fatal("config changed")
	}
}
