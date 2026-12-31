//go:build darwin || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"linkgate/internal/app"
)

type fakeNativeMenu []string

func (m *fakeNativeMenu) SetTitle(s string)   { *m = append(*m, "title:"+s) }
func (m *fakeNativeMenu) SetTooltip(s string) { *m = append(*m, "tooltip:"+s) }
func (m *fakeNativeMenu) Hide()               { *m = append(*m, "hide") }
func (m *fakeNativeMenu) Show()               { *m = append(*m, "show") }
func (m *fakeNativeMenu) Enable()             { *m = append(*m, "enable") }
func (m *fakeNativeMenu) Disable()            { *m = append(*m, "disable") }

func TestMenuFieldWrites(t *testing.T) {
	var native fakeNativeMenu
	m := newMenuRow(&native, "initial", "help")
	for i := 0; i < 5; i++ {
		m.SetTitle("initial")
		m.SetTooltip("help")
		m.Enable()
		m.Show()
	}
	if len(native) != 0 {
		t.Fatal(native)
	}
	for i := 0; i < 5; i++ {
		m.SetTitle("updated")
		m.SetTooltip("help")
		m.Disable()
		m.Hide()
	}
	m.Show()
	m.Enable()
	m.SetTooltip("new help")
	if want := (fakeNativeMenu{"title:updated", "disable", "hide", "show", "enable", "tooltip:new help"}); !reflect.DeepEqual(native, want) {
		t.Fatal(native)
	}
}

type fakeHTTP func(*http.Request) (*http.Response, error)

func (f fakeHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAuthenticatedTupleSurvivesStagedChanges(t *testing.T) {
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	const oldAddr, newAddr = "127.0.0.1:8766", "127.0.0.1:18766"
	old := localSettings{configPath: config, adminAddr: oldAddr, token: "fixture-old", dataDir: "old"}
	fresh := localSettings{configPath: config, adminAddr: newAddr, token: "fixture-new", dataDir: "new"}
	var calls []string
	oldAlive, newOwned, rejectOld := true, false, false
	verify := func(_ context.Context, base string) error {
		if (base == "http://"+oldAddr && oldAlive) || (base == "http://"+newAddr && newOwned) {
			return nil
		}
		return errors.New("not owned")
	}
	httpClient := &http.Client{Transport: fakeHTTP(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.Host+" "+r.Header.Get("X-Linkgate-Token"))
		if rejectOld && r.URL.Host == oldAddr {
			return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader("unauthorized"))}, nil
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"config_path":%q, "pending_restart":["admin.listen","data_dir"]}`, config)))}, nil
	})}
	tray := &tray{keepAuthenticated: true, settings: old, cli: &client{http: httpClient},
		prepareCandidate: func(_ context.Context, s localSettings, prior string) (localSettings, string, func(time.Duration) *http.Client, error) {
			generation := "old"
			if newOwned {
				generation = "new"
			}
			if generation == prior {
				return localSettings{}, "", nil, errors.New("same generation")
			}
			return s, generation, func(time.Duration) *http.Client {
				return &http.Client{Transport: fakeHTTP(func(r *http.Request) (*http.Response, error) {
					if err := verify(r.Context(), "http://"+r.URL.Host); err != nil {
						return nil, err
					}
					return httpClient.Transport.RoundTrip(r)
				})}
			}, nil
		},
	}
	if _, err := tray.pollConnection(); err != nil {
		t.Fatal(err)
	}
	tray.settings = fresh
	if st, err := tray.pollConnection(); err != nil || len(st.PendingRestart) != 2 || tray.runningSettings().dataDir != "old" {
		t.Fatalf("staged connection: %v", err)
	}
	rejectOld = true
	if _, err := tray.pollConnection(); err == nil || len(calls) != 3 || calls[2] != oldAddr+" fixture-old" {
		t.Fatalf("401 sent candidate: %q, %v", calls, err)
	}
	oldAlive = false
	if _, err := tray.pollConnection(); err == nil || len(calls) != 3 {
		t.Fatalf("unverified target received a request: %q, %v", calls, err)
	}
	newOwned = true
	if _, err := tray.pollConnection(); err != nil || tray.runningSettings().dataDir != "new" {
		t.Fatalf("restart: %v", err)
	}
	want := []string{oldAddr + " fixture-old", oldAddr + " fixture-old", oldAddr + " fixture-old", newAddr + " fixture-new"}
	if !reflect.DeepEqual(calls, want) {
		t.Fatal(calls)
	}
	if strings.Contains(tray.panelURL(), "fixture-new") {
		t.Fatal("panel URL contains token")
	}
}

type countedUpdateInstaller struct {
	testTrayUpdateInstaller
	checks int
}

func (i *countedUpdateInstaller) Available(localSettings, trayUpdateStatus) error {
	i.checks++
	return nil
}

func TestDisconnectedUpdateIsLocalOnly(t *testing.T) {
	original := platformUpdateInstaller
	installer := &countedUpdateInstaller{}
	platformUpdateInstaller = installer
	t.Cleanup(func() { platformUpdateInstaller = original })
	s := trayUpdateStatus{State: "available", Notice: "existing"}
	c := client{verify: func(context.Context, string) error { t.Fatal("attempted a management request"); return nil }}
	if got := refreshTrayUpdate(context.Background(), c, s, localSettings{}, false); got.State != s.State || got.Notice != s.Notice {
		t.Fatalf("local refresh lost state: %#v", got)
	}
	if action, _, _ := s.eligibility(localSettings{}, false); action != "" || installer.checks != 0 {
		t.Fatalf("disconnected update checked qualification or exposed an action: %q", action)
	}
	if action, _, _ := s.eligibility(localSettings{}, true); action != "download" || installer.checks != 1 {
		t.Fatalf("expected one qualification: action=%q checks=%d", action, installer.checks)
	}
}

type installOnlyGate struct{ testTrayUpdateInstaller }

func (installOnlyGate) QualifiedAction(_ localSettings, _ trayUpdateStatus, install bool) error {
	if install {
		return errors.New("pending token change")
	}
	return nil
}

func TestTrayUpdateInstallGateDoesNotBlockDownload(t *testing.T) {
	previous := platformUpdateInstaller
	platformUpdateInstaller = installOnlyGate{}
	t.Cleanup(func() { platformUpdateInstaller = previous })
	s := trayUpdateStatus{State: "available"}
	if action, _, _ := s.eligibility(localSettings{}, true); action != "download" {
		t.Fatal(action)
	}
	candidate := app.UpdateCandidate{Channel: app.UpdateWindowsInno, Version: "1.2.3", Trust: app.UpdateTrustSigned}
	s.Transaction = &app.UpdateTransactionStatus{Phase: app.UpdateVerified, Candidate: candidate}
	s.Download = &app.UpdateDownloadStatus{State: "verified", Candidate: &candidate}
	if action, _, notice := s.eligibility(localSettings{}, true); action != "" || notice != "pending token change" {
		t.Fatal(action, notice)
	}
}

func TestStopNeedsConfirmation(t *testing.T) {
	for _, choice := range []struct {
		answer bool
		err    error
		called bool
	}{{false, nil, false}, {false, errors.New("dialog failed"), false}, {true, nil, true}} {
		called := false
		ok, err := stopPreparedAfterConfirmation(context.Background(), &tray{}, func(context.Context) (bool, error) { return choice.answer, choice.err }, func(context.Context, *tray) (func() error, error) {
			return func() error { called = true; return nil }, nil
		})
		if called != choice.called || ok != called || err != choice.err {
			t.Fatalf("unexpected stop: %v %v %v", called, ok, err)
		}
	}
}
