//go:build windows

// Package winkernel shares kernel creation and process identity between the installer and tray.
package winkernel

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// Command starts the kernel without a console or inherited installer output pipes.
// The same process can outlive its installer or tray parent.
func Command(kernel, config string) *exec.Cmd {
	cmd := exec.Command(kernel, "-config", config)
	cmd.Dir = filepath.Dir(kernel)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

type windowsKernelIdentity struct {
	PID     uint32
	Created windows.Filetime
}

func windowsKernelIdentityPath(kernel, config string) string {
	root := os.Getenv("LOCALAPPDATA")
	if root == "" {
		return ""
	}
	key := sha256.Sum256([]byte(strings.ToLower(kernel) + "\x00" + strings.ToLower(config)))
	return filepath.Join(root, "Linkgate", "logs", fmt.Sprintf("tray-kernel-%x.json", key[:16]))
}

func windowsProcessIdentity(handle windows.Handle, pid uint32, kernel string) (windowsKernelIdentity, error) {
	var identity windowsKernelIdentity
	var name [32768]uint16
	n := uint32(len(name))
	if err := windows.QueryFullProcessImageName(handle, 0, &name[0], &n); err != nil {
		return identity, err
	}
	if !strings.EqualFold(windows.UTF16ToString(name[:n]), kernel) {
		return identity, errors.New("内核程序路径不匹配")
	}
	var exited, usedKernel, usedUser windows.Filetime
	if err := windows.GetProcessTimes(handle, &identity.Created, &exited, &usedKernel, &usedUser); err != nil {
		return identity, err
	}
	identity.PID = pid
	return identity, nil
}

// Remember records only a freshly launched child so the tray can stop it across restarts.
func Remember(kernel, config string, pid uint32) error {
	path := windowsKernelIdentityPath(kernel, config)
	if path == "" {
		return errors.New("LOCALAPPDATA unavailable")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	identity, err := windowsProcessIdentity(h, pid, kernel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(identity)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// StopRemembered stops a child only after verifying its original creation time and executable path.
func StopRemembered(kernel, config string) (bool, error) {
	path := windowsKernelIdentityPath(kernel, config)
	if path == "" {
		return false, nil
	}
	var want windowsKernelIdentity
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || json.Unmarshal(data, &want) != nil || want.PID == 0 {
		return false, errors.New("无法读取托盘记录的内核身份")
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, want.PID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return false, nil // PID is no longer in use.
	}
	if err != nil {
		return false, errors.New("无法打开内核进程以停止")
	}
	defer windows.CloseHandle(h)
	actual, err := windowsProcessIdentity(h, want.PID, kernel)
	if err != nil || actual != want {
		return false, nil // Stale PID, never terminate a different process.
	}
	if state, err := windows.WaitForSingleObject(h, 0); err == nil && state == windows.WAIT_OBJECT_0 {
		return true, nil
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		return false, errors.New("无法终止已确认归属的内核")
	}
	if state, err := windows.WaitForSingleObject(h, 5000); err != nil || state != windows.WAIT_OBJECT_0 {
		return false, errors.New("等待内核进程退出超时")
	}
	return true, nil
}
