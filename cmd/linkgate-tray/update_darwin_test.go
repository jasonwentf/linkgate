//go:build darwin

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"linkgate/internal/app"

	"golang.org/x/sys/unix"
)

func TestDarwinUpdatePlistOwnership(t *testing.T) {
	u := darwinManualUpdate{home: "/tmp/example", config: "/tmp/example/.linkgate/config.yaml"}
	bin := "/tmp/example/.linkgate/bin/linkgate-tray"
	p := darwinUpdatePlist{darwinTrayAgent: darwinTrayAgent{Label: "tray", ProgramArguments: []string{bin}}, RunAtLoad: true,
		EnvironmentVariables: map[string]string{"LINKGATE_CONFIG": u.config}}
	if err := u.verifyPlist(p, "tray", bin, false); err != nil {
		t.Fatal(err)
	}
	p.EnvironmentVariables["LINKGATE_CONFIG"] = "/tmp/other/config.yaml"
	if err := u.verifyPlist(p, "tray", bin, false); err == nil {
		t.Fatal("accepted different config")
	}
	p.EnvironmentVariables["LINKGATE_CONFIG"] = u.config
	p.Program = "/tmp/Linkgate.app/Contents/MacOS/linkgate-tray"
	if err := u.verifyPlist(p, "tray", bin, false); err == nil {
		t.Fatal("accepted a bundle's Program override")
	}
	p.Program = ""
	p.ProgramArguments[0] = "/opt/homebrew/bin/linkgate-tray"
	if err := u.verifyPlist(p, "tray", bin, false); err == nil {
		t.Fatal("accepted a Homebrew path")
	}
}

func TestDarwinUpdateListenerOwnership(t *testing.T) {
	for _, tc := range []struct {
		fields string
		owned  bool
	}{
		{"p41\nf6\nn127.0.0.1:8766\n", true},
		{"p41\nf6\nn*:8766\n", true},
		{"p41\nf6\nn127.0.0.1:8766\np42\nf7\nn127.0.0.2:8766\n", false},
		{"p41\nf6\nn127.0.0.2:8766\n", false},
		{"n127.0.0.1:8766\n", false},
	} {
		if got := darwinUpdateListenerOwned([]byte(tc.fields), 41, "127.0.0.1:8766", "8766"); got != tc.owned {
			t.Errorf("owned=%t, want %t for %q", got, tc.owned, tc.fields)
		}
	}
}

func darwinTestListen() (net.Listener, error) {
	// Keep fixture listeners outside macOS outgoing ephemeral ranges. The
	// listener is intentionally absent during the failed-release window.
	for i := range 100 {
		port := 20000 + (os.Getpid()+i*31)%15000
		if l, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			return l, nil
		}
	}
	return nil, fmt.Errorf("no isolated test port available")
}

func TestDarwinUpdateAquaEndToEnd(t *testing.T) {
	if os.Getenv("LINKGATE_TEST_AQUA_UPDATE") != "1" {
		t.Skip("set LINKGATE_TEST_AQUA_UPDATE=1 in an Aqua session to launch isolated jobs")
	}
	// These absolute paths, unique labels, and free loopback ports never address
	// an existing install. LaunchAgent files stay outside Library/LaunchAgents.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, agents := filepath.Join(root, "home"), filepath.Join(root, "agents")
	dataDir := filepath.Join(home, ".linkgate")
	bin := filepath.Join(dataDir, "bin")
	for _, dir := range []string{agents, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	label := "dev.linkgate.updatetest." + strconv.Itoa(os.Getpid()) + "."
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "isolated-route-ok") }))
	defer upstream.Close()
	adminListener, err := darwinTestListen()
	if err != nil {
		t.Fatal(err)
	}
	routeListener, err := darwinTestListen()
	if err != nil {
		adminListener.Close()
		t.Fatal(err)
	}
	admin, route := adminListener.Addr().String(), routeListener.Addr().String()
	adminListener.Close()
	routeListener.Close()
	config := filepath.Join(dataDir, "config.yaml")
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(config, fmt.Sprintf(`version: 1
data_dir: %q
admin:
  listen: %q
log:
  file: %q
groups:
  - name: isolated
    listen: %q
    upstreams:
      - name: local
        url: %q
`, dataDir, admin, filepath.Join(root, "kernel.log"), route, upstream.URL), 0o600)
	// Generated test credential stays in a private file and is never printed.
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dataDir, "admin.token"), fmt.Sprintf("%x\n", token), 0o600)
	u, err := newDarwinManualUpdate(home, config, agents, label+"kernel", label+"tray")
	if err != nil {
		t.Fatal(err)
	}
	if err := u.gui(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		for _, l := range []string{u.trayLabel, u.kernelLabel} {
			if err := u.bootout(cleanup, l); err != nil {
				t.Errorf("isolated job cleanup: %v", err)
			}
		}
	})
	build := func(output, target, version string) {
		t.Helper()
		args := []string{"build", "-o", output}
		if version != "" {
			args = append(args, "-ldflags", "-X linkgate/internal/app.Version="+version)
		}
		cmd := exec.CommandContext(ctx, "go", append(args, target)...)
		cmd.Dir = filepath.Join("..", "..")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build fixture: %v %s", err, out)
		}
	}
	oldKernel, newKernel, oldTray, newTray := filepath.Join(root, "old-kernel"), filepath.Join(root, "new-kernel"), filepath.Join(root, "old-tray"), filepath.Join(root, "new-tray")
	build(oldKernel, "./cmd/linkgate", "0.4.7-dev")
	build(newKernel, "./cmd/linkgate", "0.5.0")
	build(oldTray, "./cmd/linkgate-tray", "0.4.7-dev")
	build(newTray, "./cmd/linkgate-tray", "0.5.0")
	for _, path := range []string{newKernel, newTray} {
		if _, err := u.command(ctx, "/usr/bin/codesign", "-v", path); err == nil {
			if _, err := u.command(ctx, "/usr/bin/codesign", "--remove-signature", path); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := u.command(ctx, "/usr/bin/codesign", "-v", path); err == nil {
			t.Fatalf("expected unsigned fixture: %s", filepath.Base(path))
		}
	}
	for src, dst := range map[string]string{oldKernel: u.binary("linkgate"), oldTray: u.binary("linkgate-tray")} {
		if err := darwinUpdateCopy(src, dst, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for label, binary := range map[string]string{u.kernelLabel: u.binary("linkgate"), u.trayLabel: u.binary("linkgate-tray")} {
		write(u.plist(label), fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>Label</key><string>%s</string><key>ProgramArguments</key><array><string>%s</string><string>-config</string><string>%s</string></array><key>RunAtLoad</key><true/><key>KeepAlive</key><true/></dict></plist>`, label, binary, config), 0o600)
	}
	write(u.marker(), "installed\n", 0o600)
	for _, label := range []string{u.kernelLabel, u.trayLabel} {
		if err := u.bootstrap(ctx, label); err != nil {
			t.Fatal(err)
		}
	}
	assertLive := func(version string) {
		t.Helper()
		deadline, done := context.WithTimeout(ctx, 12*time.Second)
		defer done()
		var last error
		for deadline.Err() == nil {
			state, err := u.inspect(deadline)
			last = err
			if err == nil && state.tray.PID != 0 {
				b, err := u.baseline(deadline, state)
				last = err
				if err == nil && b.Version == version {
					client := newLocalHTTPClient(time.Second)
					resp, err := client.Get("http://" + route + "/isolated")
					if err == nil {
						body, readErr := io.ReadAll(resp.Body)
						resp.Body.Close()
						if readErr == nil && resp.StatusCode == http.StatusOK && string(body) == "isolated-route-ok" {
							t.Logf("Aqua: owned kernel %s, tray running, original token and local forwarding verified", version)
							return
						}
						last = fmt.Errorf("forwarding response %d", resp.StatusCode)
					} else {
						last = err
					}
				}
			}
			_ = darwinUpdateWait(deadline, 100*time.Millisecond)
		}
		t.Fatalf("expected owned kernel and forwarding version %s: %v", version, last)
	}
	phase := func(want app.UpdatePhase, history ...app.UpdatePhase) {
		t.Helper()
		j, err := app.ReadUpdateJournal(dataDir)
		if err != nil || j == nil || j.Phase != want {
			if j != nil {
				t.Fatalf("got phase %s (%s), want %s: %v", j.Phase, j.Failure, want, err)
			}
			t.Fatalf("missing %s journal: %v", want, err)
		}
		if history != nil {
			var actual []app.UpdatePhase
			for _, event := range j.History {
				actual = append(actual, event.Phase)
			}
			if !slices.Equal(actual, history) {
				t.Fatalf("journal sequence %v, expected %v", actual, history)
			}
		}
		t.Logf("transaction %s; rollback_attempts=%d", want, j.RollbackAttempts)
	}
	assertLive("0.4.7-dev")

	id := darwinStageFixture(t, u, "0.5.0", newKernel, newTray)
	before, err := u.inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	command := u.command
	u.command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "/usr/bin/codesign" && args[0] == "-s" && filepath.Base(args[len(args)-1]) == darwinSignedPrefix+"linkgate-tray" {
			return nil, errors.New("simulated signing error")
		}
		return command(ctx, name, args...)
	}
	err = u.execute(ctx, id, false)
	u.command = command
	if err == nil || !strings.Contains(err.Error(), "linkgate-tray 临时签名失败") {
		t.Fatalf("expected tray signing to block the update, got %v", err)
	}
	phase(app.UpdateVerified, app.UpdateVerified)
	if after, err := u.inspect(ctx); err != nil || before != after {
		t.Fatalf("signing failure changed the running installation: %v", err)
	}
	assertLive("0.4.7-dev")

	worker, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	worker, err = filepath.EvalSymlinks(worker)
	if err != nil {
		t.Fatal(err)
	}
	workerLabel := u.kernelLabel + ".update-" + id
	t.Cleanup(func() {
		if err := u.bootout(context.Background(), workerLabel); err != nil {
			t.Errorf("isolated worker cleanup: %v", err)
		}
	})
	if err := u.launchWithWorker(ctx, id, "0.9.0", worker, nil); err == nil {
		t.Fatal("launched a version other than the user-confirmed candidate")
	}
	if err := u.launchWithWorker(ctx, id, "0.5.0", worker, []string{"-test.run=^TestDarwinUpdateLaunchedWorker$", "--", home, config, agents, label, id}); err != nil {
		t.Fatal(err)
	}
	workerCtx, workerDone := context.WithTimeout(ctx, 65*time.Second)
	defer workerDone()
	for {
		j, err := app.ReadUpdateJournal(dataDir)
		if err == nil && j != nil && (j.Phase == app.UpdateCommitted || j.Phase == app.UpdateRestored || j.Phase == app.UpdateManualRepair) {
			break
		}
		if err := darwinUpdateWait(workerCtx, 150*time.Millisecond); err != nil {
			if j != nil {
				t.Fatalf("isolated launchd worker did not finish, phase=%s failure=%s", j.Phase, j.Failure)
			}
			t.Fatal("isolated launchd worker did not finish")
		}
	}

	if j, _ := app.ReadUpdateJournal(dataDir); j == nil || j.Phase != app.UpdateCommitted {
		helper, _ := u.helperPaths(id)
		log, _ := os.ReadFile(helper + ".log")
		t.Logf("isolated worker: %s", log)
	}
	phase(app.UpdateCommitted, app.UpdateVerified, app.UpdateSnapshotReady, app.UpdateSwitching, app.UpdateVerifying, app.UpdateCommitted)
	for _, name := range []string{"linkgate", "linkgate-tray"} {
		if _, err := u.command(ctx, "/usr/bin/codesign", "-v", "--strict", u.binary(name)); err != nil {
			t.Fatalf("installed %s signature: %v", name, err)
		}
	}
	t.Log("Aqua: verified both installed binary signatures with codesign -v --strict")
	assertLive("0.5.0")

	// This native executable exits immediately and cannot listen. No remote
	// release server is available during the one offline recovery attempt.
	badKernel := filepath.Join(root, "bad-kernel")
	badExec, err := os.ReadFile("/usr/bin/false")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badKernel, badExec, 0o700); err != nil {
		t.Fatal(err)
	}
	id = darwinStageFixture(t, u, "0.6.0", badKernel, oldTray)
	if err := u.execute(ctx, id, false); err == nil || !strings.Contains(err.Error(), "已恢复") {
		t.Fatalf("expected verified rollback, got %v", err)
	}
	phase(app.UpdateRestored, app.UpdateVerified, app.UpdateSnapshotReady, app.UpdateSwitching, app.UpdateVerifying, app.UpdateRestoring, app.UpdateRestored)
	assertLive("0.5.0")

	id = darwinStageFixture(t, u, "0.7.0", oldKernel, oldTray)
	// A separate helper process bootouts both real test jobs and atomically
	// replaces only the kernel. SIGKILL leaves an actual mixed install.
	reached := filepath.Join(root, "mixed-install")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDarwinUpdateInterruptedFixture$")
	cmd.Env = append(os.Environ(), "LINKGATE_TEST_UPDATE_FIXTURE="+strings.Join([]string{home, config, agents, label, id, reached}, "|"))
	var workerLog bytes.Buffer
	cmd.Stdout, cmd.Stderr = &workerLog, &workerLog
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer cmd.Process.Kill()
	deadline, done := context.WithTimeout(ctx, 15*time.Second)
	for {
		if _, err := os.Stat(reached); err == nil {
			break
		}
		if err := darwinUpdateWait(deadline, 100*time.Millisecond); err != nil {
			done()
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("helper did not reach crash point: %s", workerLog.String())
		}
	}
	done()
	if err := cmd.Process.Signal(unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected helper killed by SIGKILL")
	}
	phase(app.UpdateSwitching)
	if _, err := u.command(ctx, "/usr/bin/codesign", "-v", "--strict", u.binary("linkgate")); err != nil {
		t.Fatalf("mixed install kernel signature: %v", err)
	}
	j, err := app.ReadUpdateJournal(dataDir)
	if err != nil || j == nil || j.Snapshot == nil {
		t.Fatalf("missing mixed-install snapshot: %v", err)
	}
	installedHash, _, err := darwinUpdateDigest(u.binary("linkgate"))
	if err != nil {
		t.Fatal(err)
	}
	signedHash, _, err := darwinUpdateDigest(filepath.Join(j.Snapshot.Directory, darwinSignedPrefix+"linkgate"))
	if err != nil || installedHash != signedHash {
		t.Fatalf("mixed install did not contain the signed target kernel: %v", err)
	}
	if err := u.execute(ctx, "", true); err != nil {
		t.Fatal(err)
	}
	phase(app.UpdateRestored, app.UpdateVerified, app.UpdateSnapshotReady, app.UpdateSwitching, app.UpdateRestoring, app.UpdateRestored)
	assertLive("0.5.0")
}

func TestDarwinUpdateLaunchedWorker(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 {
		t.Skip("isolated launchd worker")
	}
	if len(args) != 5 || !strings.HasPrefix(args[3], "dev.linkgate.updatetest.") || !strings.HasPrefix(args[1], args[0]+string(os.PathSeparator)) {
		t.Fatal("invalid isolated worker setup")
	}
	u, err := newDarwinManualUpdate(args[0], args[1], args[2], args[3]+"kernel", args[3]+"tray")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := u.execute(ctx, args[4], false); err != nil {
		t.Fatal(err)
	}
}

func TestDarwinUpdateInterruptedFixture(t *testing.T) {
	raw := os.Getenv("LINKGATE_TEST_UPDATE_FIXTURE")
	if raw == "" {
		t.Skip("internal helper subprocess")
	}
	args := strings.Split(raw, "|")
	if len(args) != 6 || !strings.HasPrefix(args[3], "dev.linkgate.updatetest.") || !strings.HasPrefix(args[1], args[0]+string(os.PathSeparator)) {
		t.Fatal("invalid isolated helper setup")
	}
	u, err := newDarwinManualUpdate(args[0], args[1], args[2], args[3]+"kernel", args[3]+"tray")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	tx, err := app.OpenUpdateTransaction(u.dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	if j := tx.Journal(); j == nil || j.ID != args[4] {
		t.Fatal("invalid transaction fixture")
	}
	verified, err := tx.Verified()
	if err != nil {
		t.Fatal(err)
	}
	state, err := u.inspect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := u.baseline(ctx, state)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.snapshot(ctx, tx, baseline, verified); err != nil {
		t.Fatal(err)
	}
	j := tx.Journal()
	m, files, err := u.snapshotFor(*j)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.StartSwitch(); err != nil {
		t.Fatal(err)
	}
	if err := u.stop(ctx, state); err != nil {
		t.Fatal(err)
	}
	kernel := files[darwinSignedPrefix+"linkgate"]
	if err := darwinUpdateCopy(filepath.Join(j.Snapshot.Directory, kernel.Name), u.binary("linkgate"), m.Modes["linkgate"], kernel); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(args[5], nil, 0o600); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	t.Fatal("expected SIGKILL")
}

func darwinStageFixture(t *testing.T, u *darwinManualUpdate, version, kernel, tray string) string {
	t.Helper()
	// Use an in-process release and the ground-layer verified-journal contract.
	// Dedicated app tests exercise anonymous download and safe tar extraction.
	tx, err := app.OpenUpdateTransaction(u.dataDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	dir, err := os.MkdirTemp(filepath.Join(u.dataDir, "updates"), "stage-")
	if err != nil {
		t.Fatal(err)
	}
	release := "linkgate_" + version + "_darwin_" + runtime.GOARCH + ".tar.gz"
	var archive bytes.Buffer
	zip := gzip.NewWriter(&archive)
	pack := tar.NewWriter(zip)
	file := func(name, src string) app.UpdateFile {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := darwinUpdateCopy(src, path, 0o600); err != nil {
			t.Fatal(err)
		}
		digest, size, err := darwinUpdateDigest(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := pack.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: size}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(pack, f); err != nil {
			t.Fatal(err)
		}
		return app.UpdateFile{Name: name, SHA256: digest, Size: size}
	}
	files := []app.UpdateFile{file("linkgate", kernel), file("linkgate-tray", tray)}
	if err := errors.Join(pack.Close(), zip.Close()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, release)
	if err := os.WriteFile(path, archive.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	digest, size, err := darwinUpdateDigest(path)
	if err != nil {
		t.Fatal(err)
	}
	candidate := app.UpdateCandidate{Release: "v" + version, Version: version, Channel: app.UpdateMacOSManual, GOOS: "darwin", GOARCH: runtime.GOARCH,
		AssetName: release, Size: size, SHA256: digest, Trust: app.UpdateTrustSHA256}
	files = append(files, app.UpdateFile{Name: release, Size: size, SHA256: digest})
	if err := tx.RecordVerified(app.VerifiedUpdate{Candidate: candidate, Directory: dir, Files: files}); err != nil {
		t.Fatal(err)
	}
	return tx.Journal().ID
}
