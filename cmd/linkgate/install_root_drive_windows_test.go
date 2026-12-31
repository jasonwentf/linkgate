package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsHostedCustomRoot(t *testing.T) {
	branch := os.Getenv("LINKGATE_WINDOWS_DRIVE_QA_DEFAULT_BRANCH")
	if os.Getenv("LINKGATE_WINDOWS_DRIVE_QA") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Getenv("RUNNER_OS") != "Windows" ||
		os.Getenv("GITHUB_EVENT_NAME") != "workflow_dispatch" || os.Getenv("GITHUB_REF_TYPE") != "branch" ||
		branch == "" || os.Getenv("GITHUB_REF") != "refs/heads/"+branch {
		t.Skip("requires explicit opt-in on a default-branch dispatch on GitHub-hosted Windows")
	}

	windowsDir, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		t.Skip("cannot identify the Windows system directory")
	}
	systemDrive := filepath.VolumeName(windowsDir) + `\`
	systemVolume := hostedDriveVolume(systemDrive)
	if systemVolume == "" {
		t.Skip("cannot verify the Windows system volume identity")
	}
	defaultRoot, defaultErr := installerDefaultRoot()
	home, homeErr := os.UserHomeDir()
	if defaultErr != nil || homeErr != nil || !filepath.IsAbs(defaultRoot) || !filepath.IsAbs(home) {
		t.Skip("cannot rule out overlap with default paths")
	}

	type candidate struct{ base, label string }
	var candidates, roots []candidate
	for _, key := range []string{"RUNNER_TEMP", "GITHUB_WORKSPACE"} {
		base := os.Getenv(key)
		if _, err := cleanInstallerRoot(base); err != nil {
			t.Logf("%s: not a usable local subdirectory", key)
			continue
		}
		drive := base[:3]
		volume := hostedDriveVolume(drive)
		if volume == "" || strings.EqualFold(drive, systemDrive) || strings.EqualFold(volume, systemVolume) {
			t.Logf("%s: not an identifiable non-system fixed volume", key)
			continue
		}
		candidates = append(candidates, candidate{base, key})
		if len(roots) == 0 || !strings.EqualFold(roots[0].base, drive) {
			roots = append(roots, candidate{drive, key + " volume root"})
		}
	}

	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal("cannot generate an exclusive fixture name")
	}
	name := "lg-drive-" + hex.EncodeToString(nonce[:])
	var sandbox string
	var pinned *checkedRoot
	// Try the managed parents first, then their volume roots. Never inspect a drive root as the target.
	for _, c := range append(candidates, roots...) {
		path := filepath.Join(c.base, name)
		if _, err := cleanInstallerRoot(filepath.Join(path, "root")); err != nil ||
			rootsOverlap(path, defaultRoot) || rootsOverlap(path, filepath.Join(home, ".linkgate")) {
			t.Logf("%s: fixture path is ineligible", c.label)
			continue
		}
		probe, err := inspectCustomRoot(path)
		if err != nil {
			t.Logf("%s: %s", c.label, hostedDriveRejection(c.base))
			continue
		}
		if !probe.missing || probe.volume == "" || strings.EqualFold(probe.volume, systemVolume) {
			probe.close()
			t.Logf("%s: fixture name occupied or volume unsafe", c.label)
			continue
		}
		volume := probe.volume
		// The production probe verified and pinned every parent, including the volume root.
		err = probe.makePrivate()
		if err != nil {
			probe.close()
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) || errors.Is(err, windows.ERROR_FILE_EXISTS) {
				t.Logf("%s: exclusive private creation denied", c.label)
				continue
			}
			t.Fatal("production private fixture creation failed")
		}
		pinned, err = inspectCustomRoot(path)
		probe.close()
		if err != nil || pinned.missing || pinned.volume != volume {
			if pinned != nil {
				pinned.close()
			}
			t.Fatal("new private fixture did not pass production inspection on its original volume")
		}
		sandbox = path
		t.Logf("using %s for the private fixture", c.label)
		break
	}
	if pinned == nil {
		t.Skip("no safe writable non-system NTFS runner parent; see scope-only diagnostics above")
	}
	defer pinned.close()

	target := filepath.Join(sandbox, "root")
	inspect := func(wantMissing bool) *checkedRoot {
		t.Helper()
		r, err := inspectCustomRoot(target)
		if err != nil {
			t.Fatal("production inspection rejected the owned fixture target")
		}
		if r.missing != wantMissing || r.volume != pinned.volume || r.stamp == "" {
			r.close()
			t.Fatal("unexpected fixture existence or physical identity")
		}
		return r
	}
	create := func() {
		t.Helper()
		r := inspect(true)
		defer r.close()
		if r.ticket() != "missing;"+pinned.stamp {
			t.Fatal("missing target was not bound to its checked parent")
		}
		if err := r.makePrivate(); err != nil {
			t.Fatal("production private target creation failed")
		}
	}
	stamp := func() string {
		t.Helper()
		r := inspect(false)
		defer r.close()
		// Probe only known filenames inside our new fixture; never enumerate directories.
		for _, name := range []string{"linkgate.exe", "linkgate-tray.exe", "install-state.json", "unins000.exe"} {
			if _, err := os.Lstat(filepath.Join(target, name)); !os.IsNotExist(err) {
				t.Fatal("an old program or installer entry is present or cannot be ruled out")
			}
		}
		if err := r.makePrivate(); !errors.Is(err, windows.ERROR_ALREADY_EXISTS) && !errors.Is(err, windows.ERROR_FILE_EXISTS) {
			t.Fatal("production creation did not refuse to adopt the existing directory")
		}
		return r.ticket()
	}
	create()
	original := stamp()
	if err := validateRootStamp(stamp(), original, original, "guard", false); err != nil {
		t.Fatal("unchanged directory failed its identity guard")
	}
	// No replacement flag; retain the old directory so its NTFS identity cannot be reused.
	retired := filepath.Join(sandbox, "old")
	if err := windows.MoveFileEx(windows.StringToUTF16Ptr(target), windows.StringToUTF16Ptr(retired), 0); err != nil {
		t.Fatal("could not rename the owned empty fixture")
	}
	create()
	replacement := stamp()
	if replacement == original || validateRootStamp(replacement, original, original, "guard", false) == nil {
		t.Fatal("guard accepted a replacement directory at the same path")
	}
	// Only the disposable runner cleans up these empty directories.
}

func hostedDriveVolume(drive string) string {
	if len(drive) != 3 || drive[1:] != `:\` {
		return ""
	}
	p := windows.StringToUTF16Ptr(drive)
	var volume [128]uint16
	if windows.GetDriveType(p) != windows.DRIVE_FIXED ||
		windows.GetVolumeNameForVolumeMountPoint(p, &volume[0], uint32(len(volume))) != nil {
		return ""
	}
	return windows.UTF16ToString(volume[:])
}

// Diagnostic only: creation always requires a successful inspectCustomRoot probe.
func hostedDriveRejection(base string) string {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "cannot identify the current token for owner checks"
	}
	prefix := base[:3]
	for i, part := range append([]string{""}, strings.Split(strings.TrimSuffix(base[3:], `\`), `\`)...) {
		scope, kind := "volume root", installerVolumeRoot
		if i != 0 {
			if part == "" {
				break
			}
			prefix = filepath.Join(prefix, part)
			scope, kind = "ancestor", installerAncestor
		}
		h, _, err := openInstallerPath(prefix, windows.READ_CONTROL|windows.FILE_LIST_DIRECTORY, true)
		if err != nil {
			return scope + ": path, reparse-point or access check failed"
		}
		defer windows.CloseHandle(h)
		if err := checkInstallerACL(h, user.User.Sid, kind); err != nil {
			if err.Error() == "安装路径由其他用户掌控" {
				return scope + ": owner check failed"
			}
			return scope + ": ACL check failed"
		}
		if i == 0 {
			var fs [128]uint16
			if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err != nil || windows.UTF16ToString(fs[:]) != "NTFS" {
				return "volume root: NTFS verification failed"
			}
		}
		var final [512]uint16
		n, err := windows.GetFinalPathNameByHandle(h, &final[0], uint32(len(final)), 0)
		if err != nil || n >= uint32(len(final)) || !sameWindowsPath(windows.UTF16ToString(final[:]), `\\?\`+prefix) {
			return scope + ": canonical path verification failed"
		}
	}
	return "parent chain passed read-only checks; production creation preflight still refused"
}
