//go:build darwin

package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestDarwinTerminalExpiresAfterMarkerAndPlistChange(t *testing.T) {
	f := newDarwinBootstrapFixture(t, true)
	f.loaded = false
	if err := os.WriteFile(f.marker, []byte("uninstalled\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ensure(); err == nil || !strings.Contains(err.Error(), "已卸载") {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.marker, []byte("installed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if started, err := f.ensure(); !started || err != nil {
		t.Fatalf("marker repair remained blocked: %v %v", started, err)
	}

	f = newDarwinBootstrapFixture(t, true)
	f.loaded = false
	if err := os.WriteFile(f.plist, []byte("invalid plist"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ensure(); err == nil || f.state.terminal == nil {
		t.Fatal("expected cached validation error")
	}
	if err := os.WriteFile(f.plist, f.plistBytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if started, err := f.ensure(); !started || err != nil {
		t.Fatalf("plist repair remained blocked: %v %v", started, err)
	}
}

func TestDarwinMarkerChangeMakesExplicitRestoreAvailable(t *testing.T) {
	f := newDarwinBootstrapFixture(t, true)
	if err := os.Remove(f.plist); err != nil {
		t.Fatal(err)
	}
	f.loaded = false
	if err := os.WriteFile(f.marker, []byte("uninstalled\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _ = f.ensure()
	if available, _ := inspectDarwinRestore(f.tray, f.kernel, "test", f.agents, f.ops); available {
		t.Fatal("offered restore after uninstall")
	}
	if err := os.WriteFile(f.marker, []byte("installed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if available, err := inspectDarwinRestore(f.tray, f.kernel, "test", f.agents, f.ops); !available || err != nil {
		t.Fatalf("restore still hidden: %v", err)
	}
	if _, err := f.ensure(); err == nil || !strings.Contains(err.Error(), "注册已移除") {
		t.Fatalf("stale uninstall error: %v", err)
	}
	if started, err := ensureDarwinKernel(f.tray, f.state, f.kernel, "test", f.agents, f.ops, true); !started || err != nil {
		t.Fatalf("restore unavailable: %v", err)
	}
}

func TestDarwinRestoreInspection(t *testing.T) {
	for _, scenario := range []string{"missing", "owned-live", "registered", "uninstalled", "invalid-marker", "foreign", "missing-config", "invalid-config", "disabled", "reachable", "domain-error"} {
		t.Run(scenario, func(t *testing.T) {
			f := newDarwinBootstrapFixture(t, true)
			if scenario != "registered" {
				if err := os.Remove(f.plist); err != nil {
					t.Fatal(err)
				}
			}
			f.loaded = scenario == "owned-live" || scenario == "foreign"
			switch scenario {
			case "uninstalled", "invalid-marker":
				value := "uninstalled"
				if scenario == "invalid-marker" {
					value = "invalid"
				}
				if err := os.WriteFile(f.marker, []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			case "foreign":
				f.live.Program = "/foreign/linkgate"
			case "missing-config":
				if err := os.Remove(f.config); err != nil {
					t.Fatal(err)
				}
			case "invalid-config":
				if err := os.WriteFile(f.config, []byte("admin: ["), 0600); err != nil {
					t.Fatal(err)
				}
			case "disabled":
				if err := os.WriteFile(f.config, []byte("admin:\n  disabled: true\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "reachable":
				f.ops.health = func(*client) bool { return true }
			case "domain-error":
				f.ops.query = func(string) (darwinTrayAgent, bool, error) {
					return darwinTrayAgent{}, false, errors.New("launchd 域不匹配")
				}
			}
			available, _ := inspectDarwinRestore(f.tray, f.kernel, "test", f.agents, f.ops)
			if available != (scenario == "missing" || scenario == "owned-live") {
				t.Fatalf("available=%v", available)
			}
			if len(f.calls) != 0 {
				t.Fatal("inspection modified service")
			}
		})
	}
}

func TestDarwinTrayDomainErrorStopsQueryRestoreAndStop(t *testing.T) {
	f := newDarwinBootstrapFixture(t, true)
	calls := 0
	command := func(_ string, args ...string) ([]byte, error) {
		calls++
		if args[0] == "manageruid" {
			return []byte(strconv.Itoa(os.Getuid())), nil
		}
		if args[0] == "managername" {
			return []byte("Background"), nil
		}
		t.Fatal("wrong domain reached list or mutation")
		return nil, nil
	}
	f.ops.query = func(label string) (darwinTrayAgent, bool, error) { return queryDarwinTrayAgent(label, command) }
	if _, err := f.ensure(); err == nil || !strings.Contains(err.Error(), "launchd 域不匹配") {
		t.Fatal(err)
	}
	if _, err := ensureDarwinKernel(f.tray, f.state, f.kernel, "test", f.agents, f.ops, true); err == nil || !strings.Contains(err.Error(), "launchd 域不匹配") {
		t.Fatal(err)
	}
	if err := stopDarwinOwnedJob(f.tray, f.kernel, f.config, "test", command); err == nil || !strings.Contains(err.Error(), "launchd 域不匹配") {
		t.Fatal(err)
	}
	if len(f.calls) != 0 || calls != 6 {
		t.Fatalf("mutation=%v query calls=%d", f.calls, calls)
	}
}
