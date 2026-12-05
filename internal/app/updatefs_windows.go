//go:build windows

package app

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	updateKernel32         = syscall.NewLazyDLL("kernel32.dll")
	updateAdvapi32         = syscall.NewLazyDLL("advapi32.dll")
	updateLockFileEx       = updateKernel32.NewProc("LockFileEx")
	updateUnlockFileEx     = updateKernel32.NewProc("UnlockFileEx")
	updateLocalFree        = updateKernel32.NewProc("LocalFree")
	updateConvertSD        = updateAdvapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	updateSetFileSecurity  = updateAdvapi32.NewProc("SetFileSecurityW")
	updateGetNamedSecurity = updateAdvapi32.NewProc("GetNamedSecurityInfoW")
	updateEqualSID         = updateAdvapi32.NewProc("EqualSid")
)

func secureUpdatePath(filename string, directory bool) error {
	info, err := os.Lstat(filename)
	if err != nil || info.Mode()&os.ModeSymlink != 0 ||
		(directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return updateFailure("storage")
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return updateFailure("storage")
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return updateFailure("storage")
	}
	name, err := syscall.UTF16PtrFromString(filename)
	if err != nil {
		return updateFailure("storage")
	}
	var owner *syscall.SID
	var existing uintptr
	code, _, _ := updateGetNamedSecurity.Call(uintptr(unsafe.Pointer(name)), 1, 1,
		uintptr(unsafe.Pointer(&owner)), 0, 0, 0, uintptr(unsafe.Pointer(&existing)))
	if existing != 0 {
		defer updateLocalFree.Call(existing)
	}
	if code != 0 {
		return updateFailure("storage")
	}
	equal, _, _ := updateEqualSID.Call(uintptr(unsafe.Pointer(owner)), uintptr(unsafe.Pointer(user.User.Sid)))
	if equal == 0 {
		return updateFailure("storage")
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return updateFailure("storage")
	}
	flags := ""
	if directory {
		flags = "OICI"
	}
	// Protected DACL: only this user and SYSTEM; do not inherit a permissive
	// parent ACL. os.Chmod(0600/0700) alone does not provide privacy on Windows.
	sddl, err := syscall.UTF16PtrFromString("D:P(A;" + flags + ";FA;;;SY)(A;" + flags + ";FA;;;" + sid + ")")
	if err != nil {
		return updateFailure("storage")
	}
	var descriptor uintptr
	ok, _, _ := updateConvertSD.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	if ok == 0 {
		return updateFailure("storage")
	}
	defer updateLocalFree.Call(descriptor)
	ok, _, _ = updateSetFileSecurity.Call(uintptr(unsafe.Pointer(name)), 0x80000004, descriptor)
	if ok == 0 {
		return updateFailure("storage")
	}
	return nil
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
