//go:build darwin && cgo

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type resumeFixture struct {
	target                                         darwinResumeTarget
	ops                                            darwinResumeOps
	files                                          map[string][]byte
	config, plist, marker                          string
	loaded, disabled, oldKernel, busy, blockedPort bool
	calls, addresses                               []string
	launchError                                    error
}

func newResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	kernel := filepath.Join(home, "Applications/Linkgate.app/Contents/MacOS/linkgate")
	if err := os.MkdirAll(filepath.Dir(kernel), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(kernel, []byte("executable-fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	f := &resumeFixture{target: darwinResumeTarget{kernel: kernel, home: home, config: filepath.Join(home, ".linkgate/config.yaml"), agents: filepath.Join(home, "Library/LaunchAgents"), label: "dev.linkgate.test"}, files: make(map[string][]byte)}
	f.config = f.target.config
	f.plist = filepath.Join(f.target.agents, f.target.label+".plist")
	f.marker = filepath.Join(filepath.Dir(f.config), "."+f.target.label+".install-state")
	f.files[f.config] = []byte("version: 1\nadmin:\n  listen: 127.0.0.1:28766\ngroups:\n  - name: demo\n    listen: 127.0.0.1:28767\n")
	log := filepath.Join(filepath.Dir(f.config), "kernel.log")
	f.files[f.plist] = []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>-config</string><string>%s</string></array>
<key>EnvironmentVariables</key><dict><key>HOME</key><string>%s</string><key>LINKGATE_CONFIG</key><string>%s</string></dict>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ProcessType</key><string>Background</string>
<key>StandardOutPath</key><string>%s</string><key>StandardErrorPath</key><string>%s</string>
</dict></plist>`, f.target.label, kernel, f.config, home, f.config, log, log))
	locked := false
	f.ops = darwinResumeOps{
		lock: func(fn func() error) error { locked = true; defer func() { locked = false }(); return fn() },
		read: func(path string) ([]byte, error) {
			if !locked {
				t.Fatal("read outside install lock")
			}
			if value, ok := f.files[path]; ok {
				return value, nil
			}
			return nil, os.ErrNotExist
		},
		binary:      darwinResumeBinary,
		job:         func() (bool, error) { return f.loaded, nil },
		disabled:    func() (bool, error) { return f.disabled, nil },
		processFree: func(os.FileInfo) bool { return !f.oldKernel },
		portsFree:   func(ports []string) bool { f.addresses = ports; return !f.blockedPort },
		updating:    func(string) (bool, error) { return f.busy, nil },
		command: func(command string, args ...string) ([]byte, error) {
			if !locked {
				t.Fatal("mutation outside install lock")
			}
			f.calls = append([]string{command}, args...)
			if f.launchError != nil {
				return []byte("private fixture diagnostic"), f.launchError
			}
			f.loaded = true
			return nil, nil
		},
	}
	return f
}

func (f *resumeFixture) attempt(ctx context.Context, before *darwinResumeSnapshot) (*darwinResumeSnapshot, error) {
	return f.target.run(ctx, f.ops, before, "gui/501")
}

func TestDarwinResumeExistingRegistration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		marker  []byte
		approve bool
	}{
		{"older registration without marker", nil, true}, {"same version after stop", []byte("installed\n"), true}, {"cancel", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumeFixture(t)
			if tc.marker != nil {
				f.files[f.marker] = tc.marker
			}
			result := runDarwinAppResume(context.Background(), f.attempt, func(context.Context) bool {
				if len(f.calls) != 0 {
					t.Fatal("started before consent")
				}
				return tc.approve
			})
			if result.started != tc.approve || result.canceled == tc.approve || result.err != nil {
				t.Fatalf("result=%+v", result)
			}
			if !tc.approve {
				if len(f.calls) != 0 {
					t.Fatal("cancel mutated launchd")
				}
				return
			}
			if !reflect.DeepEqual(f.calls, []string{"/bin/launchctl", "bootstrap", "gui/501", f.plist}) {
				t.Fatal("unexpected launchd mutation")
			}
			if !reflect.DeepEqual(f.addresses, []string{"127.0.0.1:28766", "127.0.0.1:28767"}) {
				t.Fatalf("configured checks=%v", f.addresses)
			}
		})
	}
}

func TestDarwinResumeLoadedDuringConfirmationDoesNotBootstrap(t *testing.T) {
	f := newResumeFixture(t)
	confirmations := 0
	result := runDarwinAppResume(context.Background(), f.attempt, func(context.Context) bool {
		confirmations++
		f.loaded = true
		return true
	})
	if !result.alreadyLoaded || result.started || result.canceled || result.err != nil || confirmations != 1 || len(f.calls) != 0 {
		t.Fatalf("result=%+v, confirmations=%d, mutations=%d", result, confirmations, len(f.calls))
	}
}

func TestDarwinResumeRefusesAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*resumeFixture)
		want   error
	}{
		{"uninstalled", func(f *resumeFixture) { f.files[f.marker] = []byte("uninstalled\n") }, errDarwinResumeUninstall},
		{"unknown marker", func(f *resumeFixture) { f.files[f.marker] = []byte("unknown") }, errDarwinResumeOwner},
		{"system disabled", func(f *resumeFixture) { f.disabled = true }, errDarwinResumeDisabled},
		{"admin disabled", func(f *resumeFixture) { f.files[f.config] = []byte("admin: {disabled: true}\n") }, errDarwinResumeDisabled},
		{"invalid config", func(f *resumeFixture) { f.files[f.config] = []byte("unknown_field: true") }, errDarwinResumeConfig},
		{"manual kernel", func(f *resumeFixture) { f.oldKernel = true }, errDarwinResumeConflict},
		{"blocked port", func(f *resumeFixture) { f.blockedPort = true }, errDarwinResumeConflict},
		{"update active", func(f *resumeFixture) { f.loaded, f.busy = true, true }, errDarwinResumeBusy},
		{"missing plist", func(f *resumeFixture) { delete(f.files, f.plist) }, errDarwinResumeMissing},
		{"foreign plist", func(f *resumeFixture) {
			f.files[f.plist] = []byte(strings.ReplaceAll(string(f.files[f.plist]), f.target.kernel, "/other/linkgate"))
		}, errDarwinResumeOwner},
		{"overridden launchd key", func(f *resumeFixture) {
			f.files[f.plist] = []byte(strings.ReplaceAll(string(f.files[f.plist]), "</dict></plist>", "<key>UserName</key><string>root</string></dict></plist>"))
		}, errDarwinResumeOwner},
		{"GUI domain query", func(f *resumeFixture) {
			f.ops.job = func() (bool, error) { return false, errors.New("private fixture diagnostic") }
		}, errDarwinResumeOwner},
		{"disabled query", func(f *resumeFixture) {
			f.ops.disabled = func() (bool, error) { return false, errors.New("private fixture diagnostic") }
		}, errDarwinResumeOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, stage := range []string{"before prompt", "during prompt"} {
				t.Run(stage, func(t *testing.T) {
					f := newResumeFixture(t)
					if stage == "before prompt" {
						tc.change(f)
					}
					result := runDarwinAppResume(context.Background(), f.attempt, func(context.Context) bool {
						if stage == "before prompt" {
							t.Fatal("unsafe preflight prompted")
						}
						tc.change(f)
						return true
					})
					if result.started || result.err == nil || len(f.calls) != 0 {
						t.Fatalf("unsafe start: %+v", result)
					}
					if result.err != tc.want && !(stage == "during prompt" && result.err == errDarwinResumeChanged) {
						t.Fatalf("got %v, want %v", result.err, tc.want)
					}
				})
			}
		})
	}
}

func TestDarwinResumeDoesNotRetryUncertainBootstrap(t *testing.T) {
	f := newResumeFixture(t)
	f.launchError = errors.New("private fixture failure")
	result := runDarwinAppResume(context.Background(), f.attempt, func(context.Context) bool { return true })
	if result.started || result.err != errDarwinResumeLaunch || len(f.calls) != 4 {
		t.Fatalf("unsafe or unredacted result: %+v", result)
	}
}

func TestDarwinResumeRejectsOldKernelOnUnrelatedPort(t *testing.T) {
	const uid = 501
	proc := func(pid int32, name string) unix.KinfoProc {
		var p unix.KinfoProc
		p.Proc.P_pid, p.Eproc.Ucred.Uid = pid, uid
		copy(p.Proc.P_comm[:], name)
		return p
	}
	self, other := proc(91, "linkgate-tray"), proc(92, "linkgate")
	for _, tc := range []struct {
		path  string
		allow bool
	}{
		{"/old/Linkgate.app/Contents/MacOS/linkgate", false},
		{"/old/Linkgate.app/Contents/MacOS/linkgate-tray", true},
		{"", false},
	} {
		if got := noDarwinResumeKernel([]unix.KinfoProc{self, other}, uid, 91, nil, func(int) string { return tc.path }); got != tc.allow {
			t.Fatalf("process proof=%v, want %v", got, tc.allow)
		}
	}
}

func TestDarwinResumeRejectsRenamedHardLinkedKernel(t *testing.T) {
	f := newResumeFixture(t)
	binary, err := darwinResumeBinary(f.target.kernel)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(f.target.home, "renamed-binary")
	if err := os.Link(f.target.kernel, alias); err != nil {
		t.Fatal(err)
	}
	const uid = 501
	var self, other unix.KinfoProc
	self.Proc.P_pid, self.Eproc.Ucred.Uid = 91, uid
	other.Proc.P_pid, other.Eproc.Ucred.Uid = 92, uid
	copy(other.Proc.P_comm[:], "renamed-binary")
	if noDarwinResumeKernel([]unix.KinfoProc{self, other}, uid, 91, binary, func(int) string { return alias }) {
		t.Fatal("same kernel accepted under another executable name")
	}
}

func TestDarwinResumeLateConsentDoesNotStart(t *testing.T) {
	f := newResumeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := runDarwinAppResume(ctx, f.attempt, func(context.Context) bool { cancel(); return true })
	if !result.canceled || result.started || len(f.calls) != 0 {
		t.Fatalf("stale consent: %+v", result)
	}
}

func TestDarwinResumeDisabledOutput(t *testing.T) {
	for _, tc := range []struct {
		body              string
		disabled, invalid bool
	}{
		{"", false, false}, {`"other" => enabled`, false, false}, {`"test" => disabled`, true, false},
		{`"test" => true`, true, false}, {`"test" => enabled`, false, false}, {`"test" => maybe`, false, true},
		{"\"test\" => disabled\n\"test\" => enabled", false, true}, {"not recognized", false, true},
	} {
		got, err := darwinResumeDisabled([]byte("disabled services = {\n"+tc.body+"\n}"), "test")
		if got != tc.disabled || (err != nil) != tc.invalid {
			t.Fatalf("body=%q disabled=%v err=%v", tc.body, got, err)
		}
	}
}
