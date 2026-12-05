package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type updateTransactionFixture struct {
	dataDir  string
	tx       *UpdateTransaction
	baseline UpdateBaseline
	snapshot UpdateSnapshot
	live     string
	running  bool
	restores int
}

func newUpdateTransactionFixture(t *testing.T) *updateTransactionFixture {
	t.Helper()
	f := &updateTransactionFixture{dataDir: t.TempDir(), running: true}
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("new-program"), nil, nil)
	verified, err := fetcher.Fetch(context.Background(), f.dataDir, selection)
	if err != nil {
		t.Fatal(err)
	}
	f.tx, err = OpenUpdateTransaction(f.dataDir, NewEventLog(20))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.tx.Close() })
	if err := f.tx.RecordVerified(verified); err != nil {
		t.Fatal(err)
	}
	f.live = filepath.Join(f.dataDir, "installed-program")
	if err := os.WriteFile(f.live, []byte("old-program"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.baseline = UpdateBaseline{Channel: UpdateWindowsInno, Version: "1.0.0", ProgramSHA256: updateTestDigest([]byte("old-program")),
		Process:    UpdateProcessIdentity{PID: 10, Instance: "old-birth", Owner: "current-user", Executable: f.live},
		ConfigPath: filepath.Join(f.dataDir, "config.yaml"), ConfigSHA256: updateTestDigest([]byte("original-config")),
		LaunchMethod: "test-owned-launcher", Components: []UpdateComponentState{{Name: "kernel", Running: true}, {Name: "tray", Running: false}}, Healthy: true}
	return f
}

func (f *updateTransactionFixture) prepareSnapshot(t *testing.T) {
	t.Helper()
	directory, err := f.tx.NewSnapshotDirectory()
	if err != nil {
		t.Fatal(err)
	}
	f.snapshot = UpdateSnapshot{Directory: directory, OfflineReady: true}
	for _, name := range []string{"program", "config", "launcher"} {
		data := []byte("old-" + name)
		if err := os.WriteFile(filepath.Join(directory, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		f.snapshot.Files = append(f.snapshot.Files, UpdateFile{Name: name, Size: int64(len(data)), SHA256: updateTestDigest(data)})
	}
	if err := f.tx.SnapshotReady(f.baseline, f.snapshot); err != nil {
		t.Fatal(err)
	}
}

func (f *updateTransactionFixture) hooks(t *testing.T) UpdateRecoveryHooks {
	t.Helper()
	return UpdateRecoveryHooks{
		Observe: func(ctx context.Context, journal UpdateJournal) (UpdateRecoveryObservation, error) {
			data, err := os.ReadFile(f.live)
			if err != nil {
				return UpdateRecoveryObservation{}, err
			}
			return UpdateRecoveryObservation{OriginalFiles: string(data) == "old-program", OriginalRuntime: f.running, TargetFiles: string(data) == "new-program"}, nil
		},
		Restore: func(ctx context.Context, journal UpdateJournal) error {
			if journal.Phase != UpdateRestoring || journal.RollbackAttempts != 1 {
				t.Error("rollback intent not handed to helper")
			}
			persisted, err := ReadUpdateJournal(f.dataDir)
			if err != nil || persisted.Phase != UpdateRestoring || persisted.RollbackAttempts != 1 {
				t.Error("restore called before durable intent")
			}
			f.restores++
			if err := os.WriteFile(f.live, []byte("old-program"), 0o600); err != nil {
				return err
			}
			f.running = true
			return nil
		},
	}
}

func (f *updateTransactionFixture) reopen(t *testing.T) {
	t.Helper()
	if err := f.tx.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.tx, err = OpenUpdateTransaction(f.dataDir, NewEventLog(20))
	if err != nil {
		t.Fatal(err)
	}
}

func TestUpdateTransactionPowerLossEveryPhase(t *testing.T) {
	for _, phase := range []UpdatePhase{UpdateVerified, UpdateSnapshotReady, UpdateSwitching, UpdateVerifying, UpdateCommitted, UpdateRestoring, UpdateRestored, UpdateManualRepair} {
		t.Run(string(phase), func(t *testing.T) {
			f := newUpdateTransactionFixture(t)
			if phase != UpdateVerified {
				f.prepareSnapshot(t)
			}
			if phase != UpdateVerified && phase != UpdateSnapshotReady {
				if err := f.tx.StartSwitch(); err != nil {
					t.Fatal(err)
				}
				// Partial pair replacement and stopped old process simulate a cut
				// between platform operations, rather than trusting phase alone.
				_ = os.WriteFile(f.live, []byte("mixed-programs"), 0o600)
				f.running = false
				if phase == UpdateVerifying || phase == UpdateCommitted {
					if err := f.tx.StartVerification(); err != nil {
						t.Fatal(err)
					}
				}
				if phase == UpdateCommitted || phase == UpdateRestoring || phase == UpdateRestored || phase == UpdateManualRepair {
					j := f.tx.Journal()
					j.Phase = phase
					if phase == UpdateRestoring || phase == UpdateRestored || phase == UpdateManualRepair {
						j.RollbackAttempts = 1
					}
					if err := f.tx.persist(j); err != nil {
						t.Fatal(err)
					}
				}
			}
			f.reopen(t)
			err := f.tx.Recover(context.Background(), f.hooks(t))
			journal := f.tx.Journal()
			switch phase {
			case UpdateManualRepair:
				if updateFailureKind(err) != "manual_repair" || f.restores != 0 || journal.Phase != phase {
					t.Fatal("manual repair retried")
				}
			case UpdateVerified, UpdateCommitted, UpdateRestored:
				if err != nil || f.restores != 0 || journal.Phase != phase {
					t.Fatalf("terminal/download-only state touched: %v", err)
				}
			default:
				wantRestores := 1
				if phase == UpdateSnapshotReady {
					wantRestores = 0
				}
				if err != nil || journal.Phase != UpdateRestored || f.restores != wantRestores {
					t.Fatalf("did not converge: %+v %v restores=%d", journal, err, f.restores)
				}
				data, _ := os.ReadFile(f.live)
				if string(data) != "old-program" || !f.running {
					t.Fatal("claimed restored without original bytes and runtime")
				}
				f.reopen(t)
				if err := f.tx.Recover(context.Background(), f.hooks(t)); err != nil || f.restores != wantRestores {
					t.Fatal("recovery not idempotent")
				}
			}
		})
	}
}

func TestUpdateTransactionRestoreFailureIsTerminal(t *testing.T) {
	for _, mode := range []string{"restore-error", "partial", "snapshot-corrupt", "ownership", "baseline-changed"} {
		t.Run(mode, func(t *testing.T) {
			f := newUpdateTransactionFixture(t)
			f.prepareSnapshot(t)
			if mode != "baseline-changed" {
				if err := f.tx.StartSwitch(); err != nil {
					t.Fatal(err)
				}
			}
			_ = os.WriteFile(f.live, []byte("mixed"), 0o600)
			f.running = false
			hooks := f.hooks(t)
			switch mode {
			case "restore-error":
				hooks.Restore = func(context.Context, UpdateJournal) error {
					f.restores++
					return errors.New("private.example.invalid secret")
				}
			case "partial":
				hooks.Restore = func(context.Context, UpdateJournal) error { f.restores++; return nil }
			case "snapshot-corrupt":
				_ = os.WriteFile(filepath.Join(f.snapshot.Directory, "program"), []byte("corrupted"), 0o600)
			case "ownership":
				hooks.Observe = func(context.Context, UpdateJournal) (UpdateRecoveryObservation, error) {
					return UpdateRecoveryObservation{}, errors.New("foreign owner")
				}
			}
			if err := f.tx.Recover(context.Background(), hooks); updateFailureKind(err) != "manual_repair" || f.tx.Journal().Phase != UpdateManualRepair {
				t.Fatalf("failure concealed: %v", err)
			}
			restores := f.restores
			f.reopen(t)
			if err := f.tx.Recover(context.Background(), hooks); updateFailureKind(err) != "manual_repair" || f.restores != restores {
				t.Fatal("failed restore retried")
			}
			data, _ := os.ReadFile(filepath.Join(updateDirectory(f.dataDir), "transaction.json"))
			if strings.Contains(string(data), "private.example") || strings.Contains(string(data), "secret") {
				t.Fatal("platform error leaked into journal")
			}
		})
	}
}

func updateHealthyFixture(t *testing.T, f *updateTransactionFixture) (UpdateHealthExpectation, UpdateHealthProbe) {
	t.Helper()
	expected := UpdateHealthExpectation{Version: "1.2.3", ConfigPath: f.baseline.ConfigPath, ConfigSHA256: f.baseline.ConfigSHA256,
		Process: UpdateProcessIdentity{PID: 20, Instance: "new-birth", Owner: f.baseline.Process.Owner, Executable: f.live}, Components: f.baseline.Components}
	probe := func(context.Context) (UpdateHealthObservation, error) {
		return UpdateHealthObservation{Authenticated: true, Version: expected.Version, ConfigPath: expected.ConfigPath, ConfigSHA256: expected.ConfigSHA256, Process: expected.Process, Components: expected.Components}, nil
	}
	return expected, probe
}

func TestUpdateTransactionHealthCommitAndRecovery(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprint(restart), func(t *testing.T) {
			f := newUpdateTransactionFixture(t)
			f.prepareSnapshot(t)
			if err := f.tx.StartSwitch(); err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(f.live, []byte("new-program"), 0o600)
			expected, probe := updateHealthyFixture(t, f)
			if restart {
				f.reopen(t)
				hooks := f.hooks(t)
				hooks.TargetHealth = func(context.Context, UpdateJournal) (UpdateHealthExpectation, UpdateHealthProbe, error) {
					return expected, probe, nil
				}
				if err := f.tx.Recover(context.Background(), hooks); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := f.tx.StartVerification(); err != nil {
					t.Fatal(err)
				}
				wrong := expected
				wrong.ConfigSHA256 = updateTestDigest([]byte("replacement-config"))
				if err := f.tx.Commit(context.Background(), wrong, probe); updateFailureKind(err) != "health_baseline" {
					t.Fatal("replacement config committed")
				}
				if err := f.tx.Commit(context.Background(), expected, probe); err != nil {
					t.Fatal(err)
				}
			}
			if f.tx.Journal().Phase != UpdateCommitted || f.restores != 0 {
				t.Fatal("healthy target not committed")
			}
		})
	}
}

func TestUpdateTransactionPhaseAndTamperGuards(t *testing.T) {
	f := newUpdateTransactionFixture(t)
	if err := f.tx.StartSwitch(); updateFailureKind(err) != "phase" {
		t.Fatal("switch allowed before snapshot")
	}
	if err := f.tx.RecordVerified(f.tx.Journal().Verified); updateFailureKind(err) != "transaction_active" {
		t.Fatal("overlapping transaction accepted")
	}
	baseline := f.baseline
	baseline.Healthy = false
	dir, _ := f.tx.NewSnapshotDirectory()
	if err := f.tx.SnapshotReady(baseline, UpdateSnapshot{Directory: dir, OfflineReady: true}); err == nil {
		t.Fatal("unhealthy baseline accepted")
	}
	f.prepareSnapshot(t)
	verified := f.tx.Journal().Verified
	_ = os.WriteFile(filepath.Join(verified.Directory, verified.Candidate.AssetName), []byte("tamper"), 0o600)
	if err := f.tx.StartSwitch(); err == nil {
		t.Fatal("tampered stage accepted")
	}
	if err := f.tx.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tx.Verified(); updateFailureKind(err) != "transaction_closed" {
		t.Fatal("closed transaction used")
	}
	path := filepath.Join(updateDirectory(f.dataDir), "transaction.json")
	_ = os.WriteFile(path, []byte(`{"schema_version":1,"phase":"committed"}`), 0o600)
	if _, err := OpenUpdateTransaction(f.dataDir, nil); updateFailureKind(err) != "journal" {
		t.Fatal("corrupt journal discarded")
	}
}

func TestUpdateTransactionLockAndCrashRelease(t *testing.T) {
	if os.Getenv("LINKGATE_UPDATE_LOCK_CHILD") != "" {
		tx, err := OpenUpdateTransaction(os.Getenv("LINKGATE_UPDATE_LOCK_DIR"), nil)
		if os.Getenv("LINKGATE_UPDATE_LOCK_CHILD") == "busy" {
			if updateFailureKind(err) != "busy" {
				t.Fatalf("lock bypassed: %v", err)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = tx
		os.Exit(0) // Deliberately bypass deferred Close to model process death.
	}
	dataDir := t.TempDir()
	child := func(mode string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestUpdateTransactionLockAndCrashRelease$")
		cmd.Env = append(os.Environ(), "LINKGATE_UPDATE_LOCK_CHILD="+mode, "LINKGATE_UPDATE_LOCK_DIR="+dataDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("lock child: %v %s", err, out)
		}
	}
	tx, err := OpenUpdateTransaction(dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	child("busy")
	if _, err := OpenUpdateTransaction(dataDir, nil); updateFailureKind(err) != "busy" {
		t.Fatal("same-process lock bypassed")
	}
	_ = tx.Close()
	child("crash")
	tx, err = OpenUpdateTransaction(dataDir, nil)
	if err != nil {
		t.Fatal("OS lock survived process death")
	}
	_ = tx.Close()
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(updateDirectory(dataDir), "transaction.lock"))
		if info.Mode().Perm() != 0o600 {
			t.Fatal("lock not private")
		}
	}
}

func TestUpdateHealthChecksEveryIdentityAndConsecutiveSuccess(t *testing.T) {
	f := newUpdateTransactionFixture(t)
	expected, good := updateHealthyFixture(t, f)
	for _, mode := range []string{"auth", "version", "config-path", "config-hash", "owner", "executable", "pid", "birth", "components"} {
		t.Run(mode, func(t *testing.T) {
			observation, _ := good(context.Background())
			switch mode {
			case "auth":
				observation.Authenticated = false
			case "version":
				observation.Version = "1.2.2"
			case "config-path":
				observation.ConfigPath = filepath.Join(f.dataDir, "foreign-config")
			case "config-hash":
				observation.ConfigSHA256 = updateTestDigest([]byte("other"))
			case "owner":
				observation.Process.Owner = "foreign"
			case "executable":
				observation.Process.Executable = filepath.Join(f.dataDir, "foreign-exe")
			case "pid":
				observation.Process.PID++
			case "birth":
				observation.Process.Instance = "reused-pid"
			case "components":
				observation.Components = []UpdateComponentState{{Name: "kernel", Running: true}, {Name: "tray", Running: true}}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
			defer cancel()
			if err := checkUpdateHealth(ctx, expected, func(context.Context) (UpdateHealthObservation, error) { return observation, nil }, time.Millisecond); err == nil {
				t.Fatal("bad target passed health")
			}
		})
	}
	calls := 0
	probe := func(ctx context.Context) (UpdateHealthObservation, error) {
		calls++
		if calls == 3 {
			return UpdateHealthObservation{}, errors.New("temporary failure")
		}
		return good(ctx)
	}
	if err := checkUpdateHealth(context.Background(), expected, probe, time.Millisecond); err != nil || calls != 6 {
		t.Fatalf("successes not consecutive: calls=%d err=%v", calls, err)
	}
}

func TestUpdateAdminHealthUsesOriginalTokenAndNoRedirect(t *testing.T) {
	f := newUpdateTransactionFixture(t)
	expected, _ := updateHealthyFixture(t, f)
	mode := "good"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/__linkgate/v1/status" || r.Header.Get("X-Linkgate-Token") != "original-token" {
			t.Error("not authenticated with original token")
		}
		switch mode {
		case "redirect":
			http.Redirect(w, r, "http://127.0.0.1:1/other", http.StatusFound)
		case "unauthorized":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			fmt.Fprintf(w, `{"version":"1.2.3","config_path":%q}`, expected.ConfigPath)
		}
	}))
	defer server.Close()
	probe, err := NewUpdateAdminHealthProbe(server.URL, "original-token", func(context.Context) (UpdateHealthObservation, error) {
		return UpdateHealthObservation{Process: expected.Process, ConfigSHA256: expected.ConfigSHA256, Components: expected.Components}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	observation, err := probe(context.Background())
	if err != nil || !updateHealthMatches(expected, observation) {
		t.Fatalf("valid health rejected: %+v %v", observation, err)
	}
	for _, m := range []string{"redirect", "unauthorized"} {
		mode = m
		if _, err := probe(context.Background()); err == nil {
			t.Fatal("unauthenticated health accepted")
		}
	}
	if calls != 3 {
		t.Fatal("health followed redirect")
	}
	for _, endpoint := range []string{"http://example.invalid:80", "http://127.0.0.1:80/path", "http://user:secret@127.0.0.1:80", "https://127.0.0.1:80"} {
		if _, err := NewUpdateAdminHealthProbe(endpoint, "original-token", func(context.Context) (UpdateHealthObservation, error) { return UpdateHealthObservation{}, nil }); err == nil {
			t.Fatal("unsafe health endpoint accepted")
		}
	}
}
