//go:build darwin

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"linkgate/internal/launchd"
)

func TestDarwinScriptBootoutTimeoutCompensatesOnlyConfirmedAbsence(t *testing.T) {
	for _, scenario := range []string{"absent", "still loaded", "foreign", "query unavailable", "changed plist"} {
		t.Run(scenario, func(t *testing.T) {
			home, _ := filepath.EvalSymlinks(t.TempDir())
			prefix := filepath.Join(home, "prefix")
			config := filepath.Join(prefix, "config.yaml")
			binary := filepath.Join(prefix, "bin", "linkgate")
			agents := filepath.Join(home, "Library", "LaunchAgents")
			path := filepath.Join(agents, darwinLaunchdLabel+".plist")
			state := filepath.Join(prefix, "."+darwinLaunchdLabel+".install-state")
			for _, dir := range []string{agents, filepath.Dir(binary)} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			for file, data := range map[string][]byte{path: darwinAgentPlist(binary, config, home, darwinLaunchdLabel, filepath.Join(prefix, "log")), state: []byte("installed\n")} {
				if err := os.WriteFile(file, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			original := launchd.Job{Path: path, Program: binary, PID: 42, Arguments: []string{binary, "-config", config}}
			job, loaded, attempted := original, true, false
			launches := 0
			ops := scriptInstallOps{checkGUI: func() error { return nil }, write: writeDarwinFile, remove: func(string) error { t.Fatal("removed user file"); return nil },
				query: func(label string) (launchd.Job, bool, error) {
					if label != darwinLaunchdLabel {
						return launchd.Job{}, false, nil
					}
					if attempted && scenario == "query unavailable" {
						return launchd.Job{}, false, errors.New("cannot verify state")
					}
					return job, loaded, nil
				}, process: func(int, string) (string, error) { return "42:generation", nil },
				command: func(name string, args ...string) ([]byte, error) {
					if name != "/bin/launchctl" {
						t.Fatal(name)
					}
					switch strings.Join(args, "|") {
					case "bootout|gui/501/" + darwinLaunchdLabel:
						attempted = true
						if scenario == "absent" || scenario == "changed plist" {
							loaded = false
						}
						if scenario == "foreign" {
							job.Program += ".other"
						}
						if scenario == "changed plist" {
							if err := os.WriteFile(path, []byte("different"), 0600); err != nil {
								t.Fatal(err)
							}
						}
						return nil, context.DeadlineExceeded
					case "bootstrap|gui/501|" + path:
						launches++
						job, loaded = original, true
					default:
						t.Fatal(args)
					}
					return nil, nil
				},
			}
			err := installDarwinScript(home, prefix, "gui/501", "", "", true, ops)
			if !errors.Is(err, context.DeadlineExceeded) || !attempted {
				t.Fatal(err)
			}
			if (launches == 1) != (scenario == "absent") || launches > 1 {
				t.Fatalf("unexpected compensation: %d", launches)
			}
			if got, err := os.ReadFile(state); err != nil || string(got) != "installed\n" {
				t.Fatal("uninstall intent was not rolled back", err)
			}
		})
	}
}
