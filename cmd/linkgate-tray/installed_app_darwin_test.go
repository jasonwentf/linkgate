//go:build darwin && cgo

package main

import (
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestInstalledAppAppleEventSources(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "event-fixture")
	cmd := exec.Command("/usr/bin/clang", "-framework", "Cocoa", "-framework", "ApplicationServices",
		"testdata/installed_app_event_test.m", "-o", bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile Apple event fixture: %v\n%s", err, out)
	}
	if out, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("Apple event fixture: %v\n%s", err, out)
	}
}

func TestInstalledPanelWaitsForVerifiedBackendAndCoalesces(t *testing.T) {
	now := time.Unix(1, 0)
	tr := &tray{}
	var opened []string
	var warnings []panelOpenFailure
	checks := 0
	r := &installedPanelRequest{
		wake: make(chan struct{}, 1), now: func() time.Time { return now },
		verify: func(*tray) (string, error) {
			checks++
			if checks == 1 {
				return "", errors.New("listener changed")
			}
			return "http://127.0.0.1:18768/__linkgate/ui", nil
		},
		open: func(url string) error {
			opened = append(opened, url)
			now = now.Add(time.Second)
			return nil
		},
		warn: func(reason panelOpenFailure) { warnings = append(warnings, reason) },
	}
	tr.connected = true
	r.advance(tr, false) // Normal startup/recovery even when healthy, without an OS intent.
	tr.connected = false
	r.request(now) // Cold event can arrive before the Go loop or menu starts.
	r.request(now)
	<-r.wake
	r.begin(now)
	r.advance(tr, false)
	if checks != 0 || len(opened) != 0 {
		t.Fatal("open attempted while disconnected")
	}
	tr.connected = true
	r.advance(tr, false)
	if checks != 1 || len(opened) != 0 || r.claim(now) {
		t.Fatal("unverified connection opened or concurrent menu action was admitted")
	}
	r.request(now.Add(time.Second))
	r.advance(tr, false)
	r.request(now.Add(panelTapCooldown / 2))
	r.advance(tr, false)
	if len(r.wake) != 0 || checks != 2 || !reflect.DeepEqual(opened, []string{"http://127.0.0.1:18768/__linkgate/ui"}) || len(warnings) != 0 {
		t.Fatalf("unexpected effects: wake=%d checks=%d opens=%v warnings=%v", len(r.wake), checks, opened, warnings)
	}
	now = now.Add(panelTapCooldown)
	r.request(now) // A later intentional Finder reopen must work again.
	if len(r.wake) != 1 {
		t.Fatal("later reopen blocked")
	}
	<-r.wake
	r.begin(now)
	r.advance(tr, false)
	if checks != 3 || len(opened) != 2 {
		t.Fatal("later reopen not dispatched exactly once")
	}
}

func TestInstalledPanelFailuresNeverAutoRetryBrowser(t *testing.T) {
	for _, tc := range []struct {
		name                string
		connected, updating bool
		want                panelOpenFailure
		opens               int
	}{
		{"not ready", false, false, panelBackendUnavailable, 0},
		{"update", true, true, panelUpdateInProgress, 0},
		{"browser", true, false, panelBrowserUnavailable, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Unix(1, 0)
			var failures []panelOpenFailure
			opens := 0
			r := &installedPanelRequest{
				wake: make(chan struct{}, 1), now: func() time.Time { return now },
				verify: func(*tray) (string, error) { return "fixture", nil },
				open:   func(string) error { opens++; return errors.New("no default browser") },
				warn:   func(reason panelOpenFailure) { failures = append(failures, reason) },
			}
			tr := &tray{connected: tc.connected}
			r.request(now)
			<-r.wake
			r.begin(now)
			r.advance(tr, tc.updating)
			now = now.Add(installedPanelWait)
			r.advance(tr, false)
			tr.connected = true
			r.advance(tr, false)
			if opens != tc.opens || !reflect.DeepEqual(failures, []panelOpenFailure{tc.want}) {
				t.Fatalf("opens=%d warnings=%v", opens, failures)
			}
		})
	}
}

func TestVerifiedDarwinAppPanelURLUsesActiveTuple(t *testing.T) {
	oldVerify := verifyPanelTarget
	t.Cleanup(func() { verifyPanelTarget = oldVerify })
	checks := 0
	verifyPanelTarget = func(*tray) error { checks++; return nil }
	tr := &tray{keepAuthenticated: true, activeGeneration: "fixture", settings: localSettings{adminAddr: "127.0.0.1:24444"}, cli: &client{token: "fixture-only"}}
	for _, base := range []string{"http://127.0.0.1:18766", "http://[::1]:18767"} {
		tr.cli.base = base
		if got, err := verifiedDarwinAppPanelURL(tr); err != nil || got != base+"/__linkgate/ui" {
			t.Fatalf("got %q: %v", got, err)
		}
	}
	for _, base := range []string{"http://127.0.0.1:18766?bad", "http://user@127.0.0.1:18766", "http://192.0.2.1:18766"} {
		tr.cli.base = base
		if got, err := verifiedDarwinAppPanelURL(tr); err == nil || got != "" {
			t.Fatal("unsafe address accepted")
		}
	}
	if checks != 5 {
		t.Fatal("ownership check bypassed")
	}
	tr.cli.base = "http://127.0.0.1:18766"
	verifyPanelTarget = func(*tray) error { return errors.New("foreign owner") }
	if got, err := verifiedDarwinAppPanelURL(tr); err == nil || got != "" {
		t.Fatal("foreign owner accepted")
	}
}
