//go:build windows

package app

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	updateKernel32        = syscall.NewLazyDLL("kernel32.dll")
	updateLockFileEx      = updateKernel32.NewProc("LockFileEx")
	updateUnlockFileEx    = updateKernel32.NewProc("UnlockFileEx")
	updateSetFileSecurity = windows.NewLazySystemDLL("advapi32.dll").NewProc("SetFileSecurityW")
)

func secureUpdatePath(filename string, directory bool) error {
	info, err := os.Lstat(filename)
	if err != nil || info.Mode()&os.ModeSymlink != 0 ||
		(directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return updateFailure("storage")
	}
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return updateFailure("storage")
	}
	existing, err := windows.GetNamedSecurityInfo(filename, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return updateFailure("storage")
	}
	owner, _, err := existing.Owner()
	if err != nil || !windowsUpdateOwnerMatches(owner, user.User.Sid, token) {
		return updateFailure("storage")
	}
	flags := ""
	if directory {
		flags = "OICI"
	}
	// Protected DACL: only this user and SYSTEM; do not inherit a permissive
	// parent ACL. os.Chmod(0600/0700) alone does not provide privacy on Windows.
	sid := user.User.Sid.String()
	if sid == "" {
		return updateFailure("storage")
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;SY)(A;" + flags + ";FA;;;" + sid + ")")
	if err != nil {
		return updateFailure("storage")
	}
	name, err := windows.UTF16PtrFromString(filename)
	if err != nil {
		return updateFailure("storage")
	}
	// Set only this object's DACL; SetNamedSecurityInfo can propagate it to
	// existing children, which have their own ownership checks.
	ok, _, _ := updateSetFileSecurity.Call(uintptr(unsafe.Pointer(name)),
		uintptr(windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION), uintptr(unsafe.Pointer(descriptor)))
	if ok == 0 {
		return updateFailure("storage")
	}
	return nil
}

func windowsUpdateOwnerMatches(owner, user *windows.SID, token windows.Token) bool {
	if owner == nil {
		return false
	}
	if owner.Equals(user) {
		return true
	}
	// Windows can assign Administrators (rather than TokenUser) as the owner
	// of objects created by an elevated process. Never accept another group,
	// or grant access to Administrators through the update DACL.
	if !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) || !token.IsElevated() {
		return false
	}
	var info struct {
		owner *windows.SID
		data  [68]byte // SECURITY_MAX_SID_SIZE; the SID is stored in this buffer.
	}
	var size uint32
	err := windows.GetTokenInformation(token, windows.TokenOwner, (*byte)(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), &size)
	return err == nil && info.owner != nil && owner.Equals(info.owner)
}

func lockUpdateFile(file *os.File) error {
	var overlapped syscall.Overlapped
	ok, _, _ := updateLockFileEx.Call(file.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
	if ok == 0 {
		return updateFailure("busy")
	}
	return nil
}

func unlockUpdateFile(file *os.File) {
	var overlapped syscall.Overlapped
	updateUnlockFileEx.Call(file.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlapped)))
}

func replaceUpdateJournal(from, to string) error {
	oldName, err := syscall.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	newName, err := syscall.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	ok, _, callErr := updateKernel32.NewProc("MoveFileExW").Call(uintptr(unsafe.Pointer(oldName)), uintptr(unsafe.Pointer(newName)), 0x9)
	if ok == 0 {
		return callErr
	}
	return nil
}

// Windows cannot FlushFileBuffers on a directory handle. Journal files are
// flushed before a write-through rename (replaceUpdateJournal below).
func syncUpdateDirectory(string) error { return nil }
