//go:build darwin

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"linkgate/internal/launchd"
)

func TestDarwinExplicitAppInstallAcceptsReleasedScriptConfig(t *testing.T) {
	for _, mode := range []string{"initial-only", "restore", "brew-detach", "script-running", "explicit-app"} {
		t.Run(mode, func(t *testing.T) {
			f := newDarwinInstallFixture(t, false)
			receipt := scriptChannelReceipt(f.config)
			for path, data := range map[string][]byte{f.config: []byte("keep config"), f.state: []byte("uninstalled\n"), receipt: scriptChannelContents(f.config)} {
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.ops.initialOnly = mode == "initial-only"
			f.ops.restoreMissing = mode == "restore"
			f.ops.packageDetach = mode == "brew-detach"
			query := f.ops.query
			f.ops.query = func(label string) (darwinAgentIdentity, bool, error) {
				if label == darwinScriptTrayLabel {
					return darwinAgentIdentity{}, mode == "script-running", nil
				}
				return query(label)
			}
			err := f.install(mode == "brew-detach")
			after, readErr := os.ReadFile(receipt)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if mode != "explicit-app" {
				if len(f.calls) != 0 || !bytes.Equal(after, scriptChannelContents(f.config)) {
					t.Fatal("implicit action switched channels", err)
				}
				if mode != "brew-detach" && err == nil {
					t.Fatal("did not observe explicit intent guard")
				}
				return
			}
			if err != nil || !bytes.Equal(after, scriptChannelReleased(f.config)) {
				t.Fatal("explicit App transfer", err)
			}
			if got, err := os.ReadFile(f.config); err != nil || string(got) != "keep config" {
				t.Fatal("config changed")
			}
			if err := f.install(true); err != nil {
				t.Fatal("released receipt blocked App uninstall", err)
			}
		})
	}
}

func TestDarwinLegacyCustomPrefixReinstallUsesVerifiedReceipt(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	prefix := filepath.Join(home, "older custom prefix")
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	agents := filepath.Join(home, "Library", "LaunchAgents")
	if err := os.MkdirAll(agents, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(prefix, "config.yaml")
	binary := filepath.Join(prefix, "bin", "linkgate")
	data := filepath.Join(home, ".linkgate")
	plist := filepath.Join(agents, darwinLaunchdLabel+".plist")
	yaml := []byte(fmt.Sprintf("data_dir: %q\nlog:\n  file: %q\n", data, filepath.Join(data, "kernel.log")))
	for path, raw := range map[string][]byte{config: yaml, binary: []byte("old"), plist: darwinAgentPlist(binary, config, home, darwinLaunchdLabel, filepath.Join(home, "Library", "Logs", "linkgate.kernel.log"))} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stage := filepath.Join(home, "stage")
	if err := os.WriteFile(stage, []byte("new"), 0700); err != nil {
		t.Fatal(err)
	}
	domain := "gui/501"
	var job launchd.Job
	loaded := false
	ops := scriptInstallOps{checkGUI: func() error { return nil }, write: writeDarwinFile, remove: os.Remove,
		query:   func(label string) (launchd.Job, bool, error) { return job, loaded && label == darwinLaunchdLabel, nil },
		process: func(int, string) (string, error) { return "42:start", nil },
		command: func(name string, args ...string) ([]byte, error) {
			switch {
			case name == stage && strings.Join(args, "|") == "-config|"+config+"|-check":
				return nil, nil
			case name == "/bin/launchctl" && strings.Join(args, "|") == "bootstrap|"+domain+"|"+plist:
				job = launchd.Job{Path: plist, Program: binary, Arguments: []string{binary, "-config", config}, PID: 42}
				loaded = true
				return nil, nil
			default:
				t.Fatal(name, args)
				return nil, nil
			}
		},
	}
	if err := installDarwinScript(home, prefix, domain, "", "", true, ops); err != nil {
		t.Fatal(err)
	}
	if err := installDarwinScript(home, prefix, domain, stage, "", false, ops); err != nil || !loaded {
		t.Fatal("legacy prefix could not reinstall", err)
	}
	if got, err := os.ReadFile(config); err != nil || !bytes.Equal(got, yaml) {
		t.Fatal("legacy config was changed")
	}
}
