//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"linkgate/internal/app"
)

func TestInstallerRootSyntax(t *testing.T) {
	for _, path := range []string{`D:\Apps\Linkgate`, `e:\我的软件\Linkgate QA`, `C:\Linkgate+QA`} {
		if got, err := cleanInstallerRoot(path); err != nil || got != path {
			t.Errorf("valid root %q -> %q, %v", path, got, err)
		}
	}
	for _, path := range []string{`D:\`, `D:Linkgate`, `..\Linkgate`, `\\server\share\Linkgate`, `\\?\D:\Linkgate`,
		`D:\a\..\Linkgate`, `D:\Apps\Linkgate.`, `D:\Apps\ Linkgate`, `D:\Linkgate:stream`, `D:\Apps\NUL.txt`,
		`D:\Apps\LPT¹`, `D:/Linkgate`, `D:\Apps\\Linkgate`, `D:\Linkgate\`, `D:\` + strings.Repeat("测", 158)} {
		if _, err := cleanInstallerRoot(path); err == nil {
			t.Errorf("unsafe root accepted: %q", path)
		}
	}
	if !rootsOverlap(`D:\Data`, `d:\data\Linkgate`) || rootsOverlap(`D:\Data`, `D:\Data2\Linkgate`) {
		t.Error("overlap must use path components")
	}
}

func TestInstallerRegistrationAndStamp(t *testing.T) {
	const defaultDir = `C:\Users\fixture\AppData\Local\Linkgate`
	const selected = `D:\Private\Linkgate`
	const stamp = `volume;123;456;789;AB;CD`
	for _, tc := range []struct {
		name     string
		entries  []innoRoot
		machine  bool
		binding  string
		target   string
		allow    bool
		accepted bool
	}{
		{"fresh default", nil, false, "", defaultDir, false, true},
		{"legacy default", []innoRoot{{defaultDir, "unins000"}}, false, "", defaultDir, false, true},
		{"fresh manual custom", nil, false, "", selected, true, true},
		{"release custom denied", nil, false, "", selected, false, false},
		{"same custom root", []innoRoot{{selected, "unins001"}, {strings.ToLower(selected), "unins001"}}, false, selected + "|" + stamp, selected, true, true},
		{"custom cannot fall back", []innoRoot{{selected, "unins001"}}, false, selected + "|" + stamp, defaultDir, true, false},
		{"custom cannot auto update", []innoRoot{{selected, "unins001"}}, false, selected + "|" + stamp, selected, false, false},
		{"unbound custom", []innoRoot{{selected, "unins001"}}, false, "", selected, true, false},
		{"no move from legacy default", []innoRoot{{defaultDir, "unins000"}}, false, "", selected, true, false},
		{"missing AppId", nil, false, selected + "|" + stamp, defaultDir, true, false},
		{"old package overwrote AppId", []innoRoot{{defaultDir, "unins000"}}, false, selected + "|" + stamp, defaultDir, true, false},
		{"conflicting views", []innoRoot{{selected, "unins001"}, {defaultDir, "unins000"}}, false, "", selected, true, false},
		{"foreign machine install", nil, true, "", selected, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := reconcileInstallerRegistry(tc.entries, tc.machine, tc.binding)
			if err == nil {
				err = r.checkTarget(tc.target, defaultDir, tc.allow)
			}
			if (err == nil) != tc.accepted {
				t.Fatalf("accepted=%v, error=%v", err == nil, err)
			}
		})
	}
	for _, tc := range []struct {
		actual, registered, expected, phase string
		missing, accepted                   bool
	}{
		{stamp, stamp, "", "inspect", false, true},
		{stamp, stamp, stamp, "guard", false, true},
		{"other" + stamp, stamp, "", "inspect", false, false},
		{stamp + "0", stamp, "", "inspect", false, false},
		{"missing;" + stamp, stamp, "", "inspect", true, false},
		{"missing;" + stamp, "", "missing;" + stamp, "reserve", true, true},
		{stamp, "", "missing;" + stamp, "reserve", false, false},
		{stamp, "", "", "guard", false, false},
	} {
		if err := validateRootStamp(tc.actual, tc.registered, tc.expected, tc.phase, tc.missing); (err == nil) != tc.accepted {
			t.Errorf("physical gate %+v: %v", tc, err)
		}
	}
}

func TestWindowsFreshCustomRootObjects(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "测试 Linkgate")
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	r := &checkedRoot{path: root, user: user.User.Sid}
	if err := r.makePrivate(); err != nil {
		t.Fatal(err)
	}
	h, _, err := openInstallerPath(root, windows.READ_CONTROL, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkInstallerACL(h, r.user, installerLeaf); err != nil {
		windows.CloseHandle(h)
		t.Fatal(err)
	}
	windows.CloseHandle(h)
	if err := r.makePrivate(); err == nil {
		t.Fatal("adopted an already existing directory")
	}
	if err := r.checkContents(false, "", false, false); err != nil {
		t.Fatal(err)
	}
	if err := r.checkContents(true, "unins007", true, false); err == nil {
		t.Fatal("accepted registered root without metadata or uninstaller")
	}
	for _, name := range []string{"install-state.json", "unins007.exe", "unins007.dat"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.checkContents(false, "", false, false); err == nil {
		t.Fatal("accepted nonempty fresh root")
	}
	if err := r.checkContents(true, "unins007", true, false); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(root, "unins007.exe"), filepath.Join(parent, "hardlink.exe")); err != nil {
		t.Fatal(err)
	}
	if err := r.checkContents(true, "unins007", true, false); err == nil {
		t.Fatal("accepted a hard link in the program directory")
	}
}

func TestInstallerForeignACLDecision(t *testing.T) {
	modify := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE | windows.FILE_GENERIC_EXECUTE | windows.DELETE)
	for _, tc := range []struct {
		kind                  installerACLKind
		mask                  uint32
		inheritedOnly, reject bool
	}{
		{installerVolumeRoot, modify, false, false},
		{installerVolumeRoot, modify | installerDeleteChild, false, true},
		{installerVolumeRoot, windows.WRITE_DAC, false, true},
		{installerVolumeRoot, windows.WRITE_OWNER, false, true},
		{installerVolumeRoot, windows.GENERIC_ALL, true, false},
		{installerAncestor, windows.DELETE, false, true},
		{installerAncestor, windows.FILE_APPEND_DATA, false, false},
		{installerLeaf, modify, false, true},
		{installerLeaf, windows.FILE_APPEND_DATA, true, true},
		{installerLeaf, windows.FILE_GENERIC_READ, false, false},
	} {
		if got := installerForeignRights(tc.mask, tc.inheritedOnly, tc.kind); got != tc.reject {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}

func TestInstallerDataPathsFromFinalWorkingDirectory(t *testing.T) {
	const root = `D:\Private\Linkgate`
	const config = `C:\Fixture\profile\config.yaml`
	identity := func(path string) (string, error) { return path, nil }
	for _, tc := range []struct {
		name, token, log, data, spool string
		uninstall, ok                 bool
	}{
		{"external", `..\keys\local.token`, `E:\logs\kernel.log`, `E:\data`, `E:\spool`, false, true},
		{"relative token", `private\admin.token`, "", `E:\data`, `E:\spool`, false, false},
		{"relative log", "", `log.txt`, `E:\data`, `E:\spool`, false, false},
		{"relative data", "", "", ".", `E:\spool`, false, false},
		{"root-relative spool", "", "", `E:\data`, `\spool`, false, false},
		{"drive-relative spool", "", "", `E:\data`, `C:spool`, false, false},
		{"legacy relative log left alone", "", `old.log`, `E:\data`, `E:\spool`, true, true},
		{"snapshot collision", `backups\secret`, "", `E:\data`, `E:\spool`, true, false},
		{"program name collision", "", `linkgate.exe`, `E:\data`, `E:\spool`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &app.Config{DataDir: tc.data, Admin: app.AdminConfig{TokenFile: tc.token}, Log: app.LogConfig{File: tc.log}, Buffer: app.BufferConfig{TempDir: tc.spool}}
			if err := validateInstallerDataPaths(root, config, cfg, tc.uninstall, identity); (err == nil) != tc.ok {
				t.Fatalf("accepted=%v: %v", err == nil, err)
			}
		})
	}
	cfg := &app.Config{DataDir: `E:\data`, Log: app.LogConfig{File: `E:\alias\data.log`}, Buffer: app.BufferConfig{TempDir: `E:\spool`}}
	alias := func(path string) (string, error) {
		if path == cfg.Log.File {
			return root + `\backups\data.log`, nil
		}
		return path, nil
	}
	for _, uninstall := range []bool{false, true} {
		if err := validateInstallerDataPaths(root, config, cfg, uninstall, alias); err == nil {
			t.Fatalf("accepted physical overlap; uninstall=%v", uninstall)
		}
	}
}

func TestInstallerArchiveRequiresAllIdentityFields(t *testing.T) {
	owner := installerArchiveOwner{"user-A", `D:\Private\Linkgate`, "VOL;12;34"}
	if !sameArchiveOwner(installerArchiveOwner{"user-A", `d:\PRIVATE\Linkgate`, "vol;12;34"}, owner) {
		t.Fatal("matching archive rejected")
	}
	for _, wrong := range []installerArchiveOwner{{"user-B", owner.Root, owner.Stamp}, {owner.SID, `C:\Linkgate`, owner.Stamp}, {owner.SID, owner.Root, ""}, {owner.SID, owner.Root, "replacement"}} {
		if sameArchiveOwner(wrong, owner) {
			t.Errorf("accepted foreign archive %+v", wrong)
		}
	}
	for _, name := range []string{"admin.token", "kernel.log", "config.yaml", "cache", "restore-attempted.txt.bak"} {
		if _, ok := classifySnapshotEntry(name, "unins007", false); ok {
			t.Errorf("accepted user data %s", name)
		}
	}
	if dir, ok := classifySnapshotEntry("restore-attempted.txt", "unins007", false); !ok || dir {
		t.Fatal("attempt marker should be an owned regular file")
	}
}

func TestRegisteredInnoUninstallerCompatibility(t *testing.T) {
	const root = `D:\Some Apps\Linkgate`
	for _, tc := range []struct{ cmd, want string }{
		{`"D:\Some Apps\Linkgate\UNINS007.EXE"`, "unins007"},
		{`"d:\some apps\LINKGATE\unins019.exe"`, "unins019"},
		{`"D:\Some Apps\Linkgate\unins007.exe" /SILENT`, ""},
		{`"D:\Some Apps\Linkgate\..\Linkgate\unins007.exe"`, ""},
		{`"D:\Some Apps\Linkgate\sub\unins007.exe"`, ""},
		{`"E:\Some Apps\Linkgate\unins007.exe"`, ""},
		{`"D:\Some Apps\Linkgate\unins007.exe:extra"`, ""},
		{`"D:\Some Apps\Linkgate\unins7.exe"`, ""},
	} {
		got, err := parseRegisteredUninstaller(root, tc.cmd)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%q: got %q, %v", tc.cmd, got, err)
		}
	}
	if got, err := parseRegisteredUninstaller(`D:\Linkgate`, `D:\Linkgate\unins123.exe`); err != nil || got != "unins123" {
		t.Fatalf("unquoted standard path: %q %v", got, err)
	}
	if _, err := reconcileInstallerRegistry([]innoRoot{{root, "unins007"}, {root, "unins019"}}, false, ""); err == nil {
		t.Fatal("accepted two uninstaller registrations for one root")
	}
	for _, tc := range []struct {
		bad     string
		problem error
		pass    bool
	}{
		{"", nil, true}, {"unins007.msg", os.ErrNotExist, true}, {"unins007.dat", os.ErrNotExist, false},
		{"unins007.exe", os.ErrNotExist, false}, {"unins007.msg", errors.New("reparse point or wrong type"), false},
	} {
		err := validateUninstallerFiles(root, "unins007", func(path string) error {
			if filepath.Dir(path) != root || !uninstallerCompanion("unins007", filepath.Base(path)) {
				return fmt.Errorf("unexpected file %q", path)
			}
			if filepath.Base(path) == tc.bad {
				return tc.problem
			}
			return nil
		})
		if (err == nil) != tc.pass {
			t.Errorf("resolving %v: %v", tc, err)
		}
	}
}

func TestArchiveMatchesExactRollbackFiles(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	for _, tc := range []struct {
		name            string
		nested, dir, ok bool
	}{
		{"replaced-tray-" + id + ".lnk", false, false, true},
		{"replaced-" + id, false, true, true},
		{"replaced-tray-" + id + ".lnk", true, false, false},
		{"replaced-tray-" + id + ".lnk.bak", false, false, false},
		{"replaced-" + id + ".lnk", false, false, false},
		{"replaced-tray-not-guid.lnk", false, false, false},
		{"unins007.dat", true, false, true},
		{"unins000.dat", true, false, false},
	} {
		dir, ok := classifySnapshotEntry(tc.name, "unins007", tc.nested)
		if dir != tc.dir || ok != tc.ok {
			t.Errorf("%s => %v %v", tc.name, dir, ok)
		}
	}
}
