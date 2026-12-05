package winupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"linkgate/internal/app"
)

func TestIdentityMatrix(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Linkgate")
	config := filepath.Join(t.TempDir(), "custom config.yaml")
	kernel, tray := filepath.Join(dir, "linkgate.exe"), filepath.Join(dir, "linkgate-tray.exe")
	good := Identity{SID: "sid", Architecture: "amd64", InstallDir: dir, DefaultDir: dir, InnoDir: dir, InnoVersion: "1.2.3", Config: config, MetadataConfig: config, KernelConfig: config, TrayConfig: config, Caller: tray, HasTray: true, SocketPID: 11,
		Kernel: app.UpdateProcessIdentity{PID: 11, Instance: "11:a", Owner: "sid", Executable: kernel}, Tray: app.UpdateProcessIdentity{PID: 12, Instance: "12:b", Owner: "sid", Executable: tray}}
	if err := ValidateIdentity(good); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Identity){
		"arm64": func(i *Identity) { i.Architecture = "arm64" }, "elevated": func(i *Identity) { i.Elevated = true },
		"portable caller": func(i *Identity) { i.Caller = kernel }, "no Inno": func(i *Identity) { i.InnoVersion = "" }, "nondefault": func(i *Identity) { i.DefaultDir = "other" },
		"foreign registration": func(i *Identity) { i.InnoDir = "other" }, "missing tray": func(i *Identity) { i.HasTray = false },
		"foreign tray": func(i *Identity) { i.Tray.Owner = "foreign" }, "foreign listener": func(i *Identity) { i.SocketPID = 99 },
		"wrong program": func(i *Identity) { i.Kernel.Executable = tray }, "wrong config": func(i *Identity) { i.KernelConfig = "other" },
		"wrong tray config": func(i *Identity) { i.TrayConfig = "other" }, "weak process identity": func(i *Identity) { i.Kernel.Instance = "" },
	} {
		t.Run(name, func(t *testing.T) {
			i := good
			mutate(&i)
			if !errors.Is(ValidateIdentity(i), ErrIdentity) {
				t.Fatal("accepted incompatible owner")
			}
		})
	}
}

func fixtureSnapshot(t *testing.T, dir string) app.UpdateSnapshot {
	t.Helper()
	for _, name := range requiredSnapshotFiles {
		content := name
		if name == "snapshot.json" {
			content = `{"Present":["linkgate.exe","linkgate-tray.exe"],"KernelRunning":true,"TrayRunning":true}`
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot, err := Inventory(dir)
	if err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestSnapshotCompletenessAndTamper(t *testing.T) {
	snapshot := fixtureSnapshot(t, t.TempDir())
	for _, f := range requiredSnapshotFiles {
		incomplete := snapshot
		incomplete.Files = nil
		for _, entry := range snapshot.Files {
			if entry.Name != f {
				incomplete.Files = append(incomplete.Files, entry)
			}
		}
		if ValidateSnapshot(incomplete) == nil {
			t.Fatalf("accepted missing %s", f)
		}
	}
	if err := os.WriteFile(filepath.Join(snapshot.Directory, "linkgate-tray.exe"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if ValidateSnapshot(snapshot) == nil {
		t.Fatal("accepted modified program")
	}
}

func TestInnoKeepArguments(t *testing.T) {
	snapshot := filepath.Join(t.TempDir(), "with space")
	args, err := InnoArguments(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	for _, arg := range []string{"/VERYSILENT", "/NORESTART", "/CURRENTUSER", "/LINKGATEUPDATE=" + snapshot} {
		if !strings.Contains(got, arg) {
			t.Fatalf("missing %s", arg)
		}
	}
	for _, arg := range []string{"/TASKS", "/MERGETASKS", "/ALLUSERS", "/LOG"} {
		if strings.Contains(got, arg) {
			t.Fatalf("unexpected override %s", arg)
		}
	}
	if _, err := InnoArguments("relative"); err == nil {
		t.Fatal("accepted relative path")
	}
}

type testOperations struct {
	t                      *testing.T
	data, config, program  string
	calls                  []string
	installErr, restoreErr error
	oldRuntime             bool
}

func (o *testOperations) Baseline(context.Context) (app.UpdateBaseline, error) {
	o.calls = append(o.calls, "baseline")
	config, err := FileDigest(o.config)
	if err != nil {
		o.t.Fatal(err)
	}
	program, err := FileDigest(o.program)
	if err != nil {
		o.t.Fatal(err)
	}
	return app.UpdateBaseline{Channel: app.UpdateWindowsInno, Version: "1.0.0", ProgramSHA256: program.SHA256, ConfigPath: o.config, ConfigSHA256: config.SHA256,
		Process: app.UpdateProcessIdentity{PID: 1, Instance: "old", Owner: "sid", Executable: o.program}, LaunchMethod: "inno", Components: []app.UpdateComponentState{{Name: "kernel", Running: true}}, Healthy: true}, nil
}
func (o *testOperations) Snapshot(_ context.Context, path string) (app.UpdateSnapshot, error) {
	o.calls = append(o.calls, "snapshot")
	return fixtureSnapshot(o.t, path), nil
}
func (o *testOperations) ArmRecovery(_ context.Context, j app.UpdateJournal) error {
	o.calls = append(o.calls, "arm:"+string(j.Phase))
	return nil
}
func (o *testOperations) Install(_ context.Context, _ app.VerifiedUpdate, j app.UpdateJournal) error {
	o.calls = append(o.calls, "install:"+string(j.Phase))
	return o.installErr
}
func (o *testOperations) Start(_ context.Context, j app.UpdateJournal) error {
	o.calls = append(o.calls, "start:"+string(j.Phase))
	return nil
}
func (o *testOperations) Health(_ context.Context, j app.UpdateJournal) (app.UpdateHealthExpectation, app.UpdateHealthProbe, error) {
	o.calls = append(o.calls, "health")
	b := j.Baseline
	p := b.Process
	p.Instance = "new"
	want := app.UpdateHealthExpectation{Version: j.Verified.Candidate.Version, ConfigPath: b.ConfigPath, ConfigSHA256: b.ConfigSHA256, Process: p, Components: b.Components}
	return want, func(context.Context) (app.UpdateHealthObservation, error) {
		return app.UpdateHealthObservation{Authenticated: true, Version: want.Version, ConfigPath: want.ConfigPath, ConfigSHA256: want.ConfigSHA256, Process: want.Process, Components: want.Components}, nil
	}, nil
}
func (o *testOperations) Recovery() app.UpdateRecoveryHooks {
	return app.UpdateRecoveryHooks{
		Observe: func(_ context.Context, j app.UpdateJournal) (app.UpdateRecoveryObservation, error) {
			o.calls = append(o.calls, "observe:"+string(j.Phase))
			return app.UpdateRecoveryObservation{OriginalFiles: o.oldRuntime, OriginalRuntime: o.oldRuntime}, nil
		},
		Restore: func(_ context.Context, j app.UpdateJournal) error {
			o.calls = append(o.calls, "restore:"+string(j.Phase))
			if o.restoreErr == nil {
				o.oldRuntime = true
			}
			return o.restoreErr
		},
	}
}
func (o *testOperations) Finish(_ context.Context, j app.UpdateJournal) error {
	o.calls = append(o.calls, "finish:"+string(j.Phase))
	return nil
}

func fixtureTransaction(t *testing.T) (*testOperations, Selection) {
	t.Helper()
	dir := t.TempDir()
	tx, err := app.OpenUpdateTransaction(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	stage, err := os.MkdirTemp(filepath.Join(dir, "updates"), "stage-")
	if err != nil {
		t.Fatal(err)
	}
	name := "Linkgate-Setup-1.0.1-win64.exe"
	binary := filepath.Join(stage, name)
	if err = os.WriteFile(binary, []byte("test installer"), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := FileDigest(binary)
	if err != nil {
		t.Fatal(err)
	}
	c := app.UpdateCandidate{Release: "v1.0.1", Version: "1.0.1", Channel: app.UpdateWindowsInno, GOOS: "windows", GOARCH: "amd64", AssetName: name, Size: file.Size, SHA256: file.SHA256, Trust: app.UpdateTrustSigned, MinimumVersion: "1.0.0"}
	if err = tx.RecordVerified(app.VerifiedUpdate{Candidate: c, Directory: stage, Files: []app.UpdateFile{file}}); err != nil {
		t.Fatal(err)
	}
	return &testOperations{t: t, data: dir, config: binary, program: binary}, Selection{TransactionID: tx.Journal().ID, Version: c.Version, Channel: c.Channel}
}

func TestTransactionConvergence(t *testing.T) {
	for _, tc := range []struct {
		name             string
		install, restore bool
		want             app.UpdatePhase
		attempts         int
	}{
		{"healthy commit", false, false, app.UpdateCommitted, 0}, {"failed setup offline restore", true, false, app.UpdateRestored, 1}, {"failed restore stops", true, true, app.UpdateManualRepair, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, selected := fixtureTransaction(t)
			if tc.install {
				o.installErr = ErrPlatform
			}
			if tc.restore {
				o.restoreErr = ErrPlatform
			}
			wrong := selected
			wrong.Version = "1.0.2"
			if !errors.Is(Execute(context.Background(), o.data, wrong, o, false), ErrSelection) || len(o.calls) != 0 {
				t.Fatal("acted on unconfirmed version")
			}
			err := Execute(context.Background(), o.data, selected, o, false)
			if (err != nil) != tc.install {
				t.Fatalf("unexpected result %v", err)
			}
			journal, err := app.ReadUpdateJournal(o.data)
			if err != nil || journal.Phase != tc.want || journal.RollbackAttempts != tc.attempts {
				t.Fatalf("unexpected phase: %+v %v", journal, err)
			}
			for _, want := range []string{"baseline,snapshot,arm:snapshot_ready,install:switching"} {
				if !strings.Contains(strings.Join(o.calls, ","), want) {
					t.Fatal(o.calls)
				}
			}
			before := strings.Count(strings.Join(o.calls, ","), "restore:")
			_ = Execute(context.Background(), o.data, selected, o, true)
			if strings.Count(strings.Join(o.calls, ","), "restore:") != before {
				t.Fatal("retried a completed restoration")
			}
		})
	}
}
