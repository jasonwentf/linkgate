//go:build darwin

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
	"linkgate/internal/launchd"
)

func TestDarwinAdminExactInstallAndListenerArguments(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	config := filepath.Join(home, "config.yaml")
	tray := filepath.Join(home, "Applications", "Current.app", "Contents", "MacOS", "linkgate-tray")
	kernel := bundledKernel(tray)
	foreign := bundledKernel(filepath.Join(home, "Applications", "Other.app", "Contents", "MacOS", "linkgate-tray"))
	for _, p := range []string{config, tray, kernel, foreign} {
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	job := launchd.Job{PID: 42, Path: filepath.Join(home, "Library", "LaunchAgents", darwinLaunchdLabel+".plist"), Program: kernel, Arguments: []string{kernel, "-config", config}}
	process := func(pid int, path string) (app.UpdateProcessIdentity, error) {
		return app.UpdateProcessIdentity{PID: pid, Executable: path, Instance: "42:999:10", Owner: "fixture"}, nil
	}
	query := func(label string) (launchd.Job, bool, error) {
		if label != darwinLaunchdLabel {
			t.Fatal(label)
		}
		return job, true, nil
	}
	id, err := identifyDarwinAdmin(tray, config, home, query, process)
	if err != nil {
		t.Fatal(err)
	}
	cmd := func(name string, args ...string) ([]byte, error) {
		if name != "/usr/sbin/lsof" || !reflect.DeepEqual(args, []string{"-nP", "-a", "-iTCP:18766", "-sTCP:LISTEN", "-Fpn"}) {
			t.Fatal(name, args)
		}
		return []byte("p42\nn127.0.0.1:18766\n"), nil
	}
	if err := verifyDarwinListener("http://localhost:18766", id, process, cmd); err != nil {
		t.Fatal(err)
	}
	if err := verifyDarwinListener("http://localhost:18766", id, func(pid int, path string) (app.UpdateProcessIdentity, error) {
		p, _ := process(pid, path)
		p.Instance = "42:1000:1"
		return p, nil
	}, cmd); err == nil {
		t.Fatal("PID reuse passed")
	}
	job.Program, job.Arguments[0] = foreign, foreign
	if _, err := identifyDarwinAdmin(tray, config, home, query, process); err == nil {
		t.Fatal("authorized a different app with identical structure")
	}
}

func TestDarwinExistingProtocolKeepsOldConnection(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	cfg := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfg, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	saved := localSettings{configPath: cfg, adminAddr: "localhost:18766"}
	process := app.UpdateProcessIdentity{PID: 41, Instance: "41", Executable: "fixture"}
	port, token := "18766", "fixture-old-token-1234"
	var requests []string
	reject, foreign := false, false
	ops := darwinAdminOps{
		identify: func(context.Context) (darwinAdminIdentity, error) { return darwinAdminIdentity{process}, nil },
		transport: func(id darwinAdminIdentity, _ time.Duration) *http.Client {
			return &http.Client{Transport: fakeHTTP(func(r *http.Request) (*http.Response, error) {
				if foreign || id.process != process || r.URL.Port() != port {
					return nil, errors.New("wrong peer")
				}
				credential := r.Header.Get("X-Linkgate-Token")
				headers := http.Header{}
				status, body := 200, ""
				requests = append(requests, r.URL.Path)
				if r.Method == http.MethodHead && r.URL.Path == "/__linkgate/ui" {
					if credential != "" {
						t.Fatal("bootstrap carried secret")
					}
					headers.Add("Set-Cookie", (&http.Cookie{Name: "linkgate_token_" + port, Value: token, Path: "/__linkgate/", HttpOnly: true}).String())
				} else if credential != token {
					t.Fatal("sent a different credential")
				} else if r.URL.Path == "/__linkgate/v1/status" {
					body = fmt.Sprintf(`{"config_path":%q}`, cfg)
					if reject {
						status = 401
						body = "unauthorized"
					}
				} else if r.URL.Path == "/__linkgate/v1/settings" {
					body = fmt.Sprintf(`{"active_settings":{"data_dir":%q,"admin":{"listen":%q}}}`, dir, "localhost:"+port)
				} else {
					t.Fatal(r.URL.Path)
				}
				return &http.Response{StatusCode: status, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
		},
	}
	t1 := &tray{keepAuthenticated: true, settings: saved, cli: &client{}, prepareCandidate: func(ctx context.Context, s localSettings, prior string) (localSettings, string, func(time.Duration) *http.Client, error) {
		return prepareDarwinCandidate(ctx, s, prior, ops)
	}}
	if _, err := t1.pollConnection(); err != nil {
		t.Fatal("first start", err)
	}
	t1.settings.adminAddr = "localhost:18767"
	t1.settings.tokenFile = "fixture-unstaged"
	before := len(requests)
	if _, err := t1.pollConnection(); err != nil || t1.activeSettings.adminAddr != "127.0.0.1:18766" || len(requests) != before+1 {
		t.Fatal("healthy address changed", err)
	}
	reject = true
	before = len(requests)
	if _, err := t1.pollConnection(); err == nil || len(requests) != before+1 {
		t.Fatal("same-generation 401 fetched a secret", err)
	}
	reject = false
	process.PID, process.Instance = 42, "42"
	port, token = "18767", "fixture-new-token-1234"
	foreign = true
	before = len(requests)
	if _, err := t1.pollConnection(); err == nil || len(requests) != before {
		t.Fatal("sent to wrong peer", err)
	}
	foreign = false
	if _, err := t1.pollConnection(); err != nil || t1.activeSettings.adminAddr != "127.0.0.1:18767" || t1.cli.token != token {
		t.Fatal("reconnect", err)
	}
}

func TestDarwinConnectedStreamChecksServerSideTuple(t *testing.T) {
	p := app.UpdateProcessIdentity{PID: 42, Instance: "same", Executable: "fixture"}
	id := darwinAdminIdentity{p}
	for _, tuple := range []string{"n127.0.0.1:18766->127.0.0.1:51900", "n127.0.0.1:51900->127.0.0.1:18766", "n127.0.0.1:18766->127.0.0.1:51901"} {
		cmd := func(name string, args ...string) ([]byte, error) {
			if name != "/usr/sbin/lsof" || !reflect.DeepEqual(args, []string{"-nP", "-a", "-p", "42", "-iTCP:18766", "-sTCP:ESTABLISHED", "-Fpn"}) {
				t.Fatal(name, args)
			}
			return []byte("p42\n" + tuple + "\n"), nil
		}
		err := verifyDarwinStream(id, "127.0.0.1:18766", "127.0.0.1:51900", "18766", func(int, string) (app.UpdateProcessIdentity, error) { return p, nil }, cmd)
		if (err == nil) != (tuple == "n127.0.0.1:18766->127.0.0.1:51900") {
			t.Fatal(tuple, err)
		}
	}
}

func TestDarwinStopPinsTargetThroughConfirmation(t *testing.T) {
	for _, changed := range []bool{false, true} {
		pinned := darwinAdminIdentity{app.UpdateProcessIdentity{PID: 42, Instance: "before"}}
		locked, confirmed, stopped := false, false, false
		identify := func() (darwinAdminIdentity, error) {
			if confirmed && !locked {
				t.Fatal("recheck not locked")
			}
			return pinned, nil
		}
		ok, err := stopPreparedAfterConfirmation(context.Background(), &tray{}, func(context.Context) (bool, error) {
			confirmed = true
			if changed {
				pinned.process.Instance = "after"
			}
			return true, nil
		}, func(context.Context, *tray) (func() error, error) {
			return prepareDarwinStopTarget(identify, func(fn func() error) error { locked = true; defer func() { locked = false }(); return fn() }, func() error {
				if !locked {
					t.Fatal("stop not locked")
				}
				stopped = true
				return nil
			})
		})
		if changed {
			if err == nil || ok || stopped {
				t.Fatal("changed process was stopped")
			}
		} else if err != nil || !ok || !stopped {
			t.Fatal("pinned process not stopped", err)
		}
	}
}

func TestDarwinUpdateQualifiesEffectiveTupleBeforeCredential(t *testing.T) {
	u := &darwinManualUpdate{base: "http://127.0.0.1:18766", dataDir: "/effective", tokenPath: "/effective/admin.token"}
	active := localSettings{adminAddr: "localhost:18766", dataDir: u.dataDir, tokenFile: u.tokenPath, token: "cached"}
	if err := u.qualifySettings(active); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*localSettings){func(s *localSettings) { s.adminAddr = "localhost:18767" }, func(s *localSettings) { s.dataDir = "/pending" }, func(s *localSettings) { s.tokenFile = "/pending/admin.token" }} {
		staged := active
		mutate(&staged)
		if err := u.qualifySettings(staged); err == nil {
			t.Fatal("accepted staged tuple")
		}
	}
}
