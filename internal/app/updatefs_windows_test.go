//go:build windows

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestUpdateStorageWindowsPrivateDACL(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	// Exercise a permissive inherited ACE, not just the runner's default ACL.
	permissions, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FR;;;WD)(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := permissions.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(parent, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}

	root, err := prepareUpdateDirectory(parent)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "staged-file")
	if err := os.WriteFile(file, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := secureUpdatePath(file, false); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, flags string
	}{{root, "OICI"}, {file, ""}} {
		sd, err := windows.GetNamedSecurityInfo(tc.path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		control, _, err := sd.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatalf("update DACL is not protected: %v", err)
		}
		want, err := windows.SecurityDescriptorFromString("D:P(A;" + tc.flags + ";FA;;;SY)(A;" + tc.flags + ";FA;;;" + user.User.Sid.String() + ")")
		if err != nil {
			t.Fatal(err)
		}
		// Compare the canonical ACEs separately from the DACL control flags.
		_, gotACEs, gotOK := strings.Cut(sd.String(), "(")
		_, wantACEs, wantOK := strings.Cut(want.String(), "(")
		if !gotOK || !wantOK || gotACEs != wantACEs {
			t.Fatal("update DACL must grant full access only to SYSTEM and the current user")
		}
	}
}

func TestUpdateStorageWindowsRejectsForeignOwner(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	other, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		t.Fatal(err)
	}
	if windowsUpdateOwnerMatches(other, user.User.Sid, token) {
		t.Fatal("unrelated group accepted as update owner")
	}
}
