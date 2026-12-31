//go:build darwin

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"linkgate/internal/launchd"
)

func TestDarwinScriptProcessCommandAndLegacyPaths(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	prefix := filepath.Join(home, "custom prefix")
	if err := os.MkdirAll(prefix, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(prefix, "config.yaml")
	data := filepath.Join(home, ".linkgate")
	if err := os.WriteFile(config, []byte(fmt.Sprintf("data_dir: %q\nlog:\n  file: %q\n", data, filepath.Join(data, "kernel.log"))), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyScriptConfigRuntime(config, prefix, home, true); err != nil {
		t.Fatal(err)
	}
	if err := verifyScriptConfigRuntime(config, prefix, home, false); err == nil {
		t.Fatal("fresh prefix adopted legacy data")
	}
	binary := filepath.Join(prefix, "bin", "linkgate")
	calls := 0
	birth := func(pid int) (string, error) {
		if pid != 42 {
			t.Fatal(pid)
		}
		calls++
		return "42:10:1", nil
	}
	command := func(path string, args ...string) ([]byte, error) {
		if path != "/usr/sbin/lsof" || !slices.Equal(args, []string{"-nP", "-a", "-p", "42", "-d", "txt", "-Fpn"}) {
			t.Fatal(path, args)
		}
		return []byte("p42\nn/fixture/library\nn" + binary + "\n"), nil
	}
	if got, err := inspectScriptProcess(command, birth, 42, binary); err != nil || got != "42:10:1" || calls != 2 {
		t.Fatalf("identity=%q error=%v calls=%d", got, err, calls)
	}
}

func TestDarwinScriptOwnershipBeforeWrites(t *testing.T) {
	for _, kind := range []string{"domain", "foreign disk", "foreign live", "foreign tray", "symlink"} {
		for _, uninstall := range []bool{false, true} {
			t.Run(kind+map[bool]string{true: "/uninstall", false: "/install"}[uninstall], func(t *testing.T) {
				home, _ := filepath.EvalSymlinks(t.TempDir())
				prefix := filepath.Join(home, "prefix")
				config := filepath.Join(prefix, "config.yaml")
				agents := filepath.Join(home, "Library", "LaunchAgents")
				if err := os.MkdirAll(agents, 0700); err != nil {
					t.Fatal(err)
				}
				plist := filepath.Join(agents, darwinLaunchdLabel+".plist")
				binary := filepath.Join(prefix, "bin", "linkgate")
				owner := binary
				if kind == "foreign disk" {
					owner = filepath.Join(home, "Applications", "Other.app", "Contents", "MacOS", "linkgate")
				}
				disk := darwinAgentPlist(owner, config, home, darwinLaunchdLabel, filepath.Join(prefix, "kernel.log"))
				if err := os.WriteFile(plist, disk, 0600); err != nil {
					t.Fatal(err)
				}
				if kind == "symlink" {
					if err := os.Symlink(home, prefix); err != nil {
						t.Fatal(err)
					}
				}
				ops := scriptInstallOps{
					checkGUI: func() error {
						if kind == "domain" {
							return errors.New("wrong domain")
						}
						return nil
					},
					query: func(label string) (launchd.Job, bool, error) {
						if kind == "foreign live" && label == darwinLaunchdLabel {
							return launchd.Job{Path: plist, Program: binary, Arguments: []string{binary, "-config", config + ".other"}}, true, nil
						}
						if kind == "foreign tray" && label == darwinScriptTrayLabel {
							return launchd.Job{Program: "/usr/bin/open"}, true, nil
						}
						return launchd.Job{}, false, nil
					}, command: func(string, ...string) ([]byte, error) { t.Fatal("unexpected command"); return nil, nil },
					write: func(string, []byte, os.FileMode) error { t.Fatal("unexpected write"); return nil }, remove: func(string) error { t.Fatal("unexpected remove"); return nil },
				}
				if err := installDarwinScript(home, prefix, "gui/501", "fake-stage", "", uninstall, ops); err == nil {
					t.Fatal("accepted foreign or unverifiable install")
				}
				if got, _ := os.ReadFile(plist); string(got) != string(disk) {
					t.Fatal("plist changed")
				}
			})
		}
	}
}

func TestDarwinScriptRollbackStartupAndOrphanRefusal(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	prefix := filepath.Join(home, "prefix")
	config := filepath.Join(prefix, "config.yaml")
	agents := filepath.Join(home, "Library", "LaunchAgents")
	domain := "gui/501"
	stagedKernel, stagedTray := filepath.Join(home, "kernel"), filepath.Join(home, "tray")
	for _, path := range []string{stagedKernel, stagedTray} {
		if err := os.WriteFile(path, []byte("original"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	loaded := map[string]launchd.Job{}
	var failTray, failTrayRestore, noPID bool
	var boots int
	ops := scriptInstallOps{checkGUI: func() error { return nil }, remove: os.Remove,
		process: func(pid int, path string) (string, error) {
			if pid != 42 {
				return "", errors.New("wrong pid")
			}
			return "42:1:0", nil
		},
		write: func(path string, data []byte, mode os.FileMode) error {
			if failTrayRestore && filepath.Base(path) == darwinScriptTrayLabel+".plist" {
				return errors.New("tray plist restore failed")
			}
			return writeDarwinFile(path, data, mode)
		},
	}
	ops.query = func(label string) (launchd.Job, bool, error) { j, ok := loaded[label]; return j, ok, nil }
	ops.command = func(name string, args ...string) ([]byte, error) {
		if name == stagedKernel {
			if len(args) != 3 || args[1] != config || args[2] != "-check" {
				t.Fatal(args)
			}
			return nil, nil
		}
		if name != "/bin/launchctl" {
			t.Fatal(name)
		}
		switch args[0] {
		case "bootout":
			if len(args) != 2 || !strings.HasPrefix(args[1], domain+"/") {
				t.Fatal(args)
			}
			delete(loaded, strings.TrimPrefix(args[1], domain+"/"))
		case "bootstrap":
			if len(args) != 3 || args[1] != domain || filepath.Dir(args[2]) != agents {
				t.Fatal(args)
			}
			data, err := os.ReadFile(args[2])
			if err != nil {
				return nil, err
			}
			p, err := decodeDarwinAgent(data)
			if err != nil {
				return nil, err
			}
			if p.Label == darwinScriptTrayLabel && failTray {
				failTray = false
				return nil, errors.New("fixture bootstrap failed")
			}
			pid := 42
			if noPID {
				pid = 0
			}
			boots++
			loaded[p.Label] = launchd.Job{PID: pid, Path: args[2], Program: p.ProgramArguments[0], Arguments: p.ProgramArguments, Environment: p.EnvironmentVariables}
		default:
			t.Fatal(args)
		}
		return nil, nil
	}
	run := func(uninstall bool) error {
		return installDarwinScript(home, prefix, domain, stagedKernel, stagedTray, uninstall, ops)
	}
	if err := run(false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stagedKernel, []byte("updated"), 0700); err != nil {
		t.Fatal(err)
	}
	failTray = true
	if err := run(false); err == nil || len(loaded) != 2 {
		t.Fatalf("rollback: %v, %d jobs", err, len(loaded))
	}
	binary := filepath.Join(prefix, "bin", "linkgate")
	if got, _ := os.ReadFile(binary); string(got) != "original" {
		t.Fatal("binary not restored")
	}
	if err := run(true); err != nil || len(loaded) != 0 {
		t.Fatalf("uninstall: %v", err)
	}
	for _, label := range []string{darwinLaunchdLabel, darwinScriptTrayLabel} {
		if _, err := os.Stat(filepath.Join(agents, label+".plist")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(prefix, "."+darwinLaunchdLabel+".install-state")); string(got) != "uninstalled\n" {
		t.Fatal("missing uninstall intent")
	}
	for _, path := range []string{binary, config} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(false); err != nil || len(loaded) != 2 {
		t.Fatalf("explicit reinstall: %v", err)
	}
	if err := run(true); err != nil {
		t.Fatal(err)
	}
	prefix = filepath.Join(home, "foreign orphan")
	config = filepath.Join(prefix, "config.yaml")
	if err := os.MkdirAll(prefix, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte("foreign config"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix, ".linkgate-script-binaries"), []byte("legacy hashes are not ownership"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(false); err == nil || len(loaded) != 0 {
		t.Fatalf("orphan was taken over: %v", err)
	}
	prefix = filepath.Join(home, "unused")
	config = filepath.Join(prefix, "config.yaml")
	noPID = true
	before := boots
	if err := run(false); err == nil || boots == before || len(loaded) != 0 {
		t.Fatalf("bootstrap without PID accepted: %v", err)
	}
	retained, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	noPID = false
	if err := run(false); err != nil {
		t.Fatalf("retry in original prefix: %v", err)
	}
	if got, err := os.ReadFile(config); err != nil || string(got) != string(retained) {
		t.Fatal("retry did not preserve the config")
	}
	failTrayRestore = true
	ops.remove = func(path string) error {
		if filepath.Base(path) == darwinLaunchdLabel+".plist" {
			return errors.New("kernel plist remove failed")
		}
		return os.Remove(path)
	}
	if err := run(true); err == nil || !strings.Contains(err.Error(), "tray plist restore failed") || !strings.Contains(err.Error(), "kernel plist remove failed") {
		t.Fatalf("missing rollback errors: %v", err)
	}
	if _, ok := loaded[darwinLaunchdLabel]; !ok {
		t.Fatal("kernel was not restored independently")
	}
	if got, _ := os.ReadFile(filepath.Join(prefix, "."+darwinLaunchdLabel+".install-state")); string(got) != "installed\n" {
		t.Fatal("uninstall intent was not rolled back")
	}

}
