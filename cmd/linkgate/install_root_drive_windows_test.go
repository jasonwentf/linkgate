package main

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsHostedCustomRoot(t *testing.T) {
	if os.Getenv("LINKGATE_WINDOWS_DRIVE_QA") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Getenv("RUNNER_OS") != "Windows" ||
		os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" {
		t.Skip("requires explicit opt-in on a manually dispatched GitHub-hosted Windows runner")
	}

	// Only the runner's scratch directory is eligible; never search other directories or use a drive root.
	base := os.Getenv("RUNNER_TEMP")
	if _, err := cleanInstallerRoot(base); err != nil {
		t.Skipf("RUNNER_TEMP is not a usable local subdirectory: %v", err)
	}
	windowsDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Skipf("cannot identify the Windows system volume: %v", err)
	}
	systemDrive := filepath.VolumeName(windowsDir) + `\`
	if len(systemDrive) != 3 || strings.EqualFold(base[:3], systemDrive) {
		t.Skip("RUNNER_TEMP is not on an identifiable non-system volume")
	}
	var systemVolume [128]uint16
	if err := windows.GetVolumeNameForVolumeMountPoint(windows.StringToUTF16Ptr(systemDrive), &systemVolume[0], uint32(len(systemVolume))); err != nil {
		t.Skipf("cannot verify the Windows system volume identity: %v", err)
	}
	defaultRoot, defaultErr := installerDefaultRoot()
	home, homeErr := os.UserHomeDir()
	if defaultErr != nil || homeErr != nil || rootsOverlap(base, defaultRoot) || rootsOverlap(base, filepath.Join(home, ".linkgate")) {
		t.Skip("cannot rule out overlap with the user's default paths")
	}

	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	sandbox := filepath.Join(base, "lg-drive-"+hex.EncodeToString(nonce[:]))
	target := filepath.Join(sandbox, "root")
	if _, err := cleanInstallerRoot(target); err != nil {
		t.Skipf("runner fixture path is not eligible: %v", err)
	}
	parent, err := inspectCustomRoot(sandbox)
	if err != nil {
		t.Skipf("RUNNER_TEMP failed production volume/path/ACL checks: %v", err)
	}
	t.Cleanup(parent.close)
	if !parent.missing || strings.EqualFold(parent.volume, windows.UTF16ToString(systemVolume[:])) {
		t.Skip("runner fixture name is occupied or its physical volume is the system volume")
	}
	if err := os.Mkdir(sandbox, 0o700); err != nil {
		if os.IsExist(err) || os.IsPermission(err) {
			t.Skip("runner fixture could not be created exclusively with inherited permissions")
		}
		t.Fatal(err)
	}
	// Leave only our empty directories in RUNNER_TEMP for the disposable runner to clean.
	// Windows Mkdir inherits ACLs. Refuse an unsafe fixture rather than adjusting permissions.
	pinned, err := inspectCustomRoot(sandbox)
	if err != nil {
		t.Skipf("inherited fixture ACL or path is not safe: %v", err)
	}
	t.Cleanup(pinned.close)
	if pinned.missing || pinned.volume != parent.volume {
		t.Fatal("new fixture did not stay on the checked volume")
	}

	inspect := func(wantMissing bool) string {
		t.Helper()
		r, err := inspectCustomRoot(target)
		if err != nil {
			t.Fatal(err)
		}
		defer r.close()
		if r.missing != wantMissing || r.volume != pinned.volume || r.stamp == "" {
			t.Fatal("unexpected fixture existence or physical identity")
		}
		if err := r.checkContents(false, "", false, false); err != nil {
			t.Fatal(err)
		}
		return r.ticket()
	}
	if got := inspect(true); got != "missing;"+pinned.stamp {
		t.Fatal("missing target was not bound to its checked parent")
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	stamp := inspect(false)
	if err := validateRootStamp(inspect(false), stamp, stamp, "guard", false); err != nil {
		t.Fatalf("unchanged directory failed its identity guard: %v", err)
	}

	// Keep the old directory alive so its file index cannot be reused by the replacement.
	retired := filepath.Join(sandbox, "old")
	if err := windows.MoveFileEx(windows.StringToUTF16Ptr(target), windows.StringToUTF16Ptr(retired), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	replacement := inspect(false)
	if replacement == stamp || validateRootStamp(replacement, stamp, stamp, "guard", false) == nil {
		t.Fatal("guard accepted a replacement directory at the same path")
	}
}
