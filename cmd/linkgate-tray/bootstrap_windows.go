//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

func init() {
	bootstrapKernel = bootstrapWindowsKernel
	stopKernel = stopWindowsKernel
	trayLog = newWindowsTrayLogger()
}

func windowsPortFree(address string) (bool, error) {
	listener, err := net.Listen("tcp", address)
	if errors.Is(err, windows.WSAEADDRINUSE) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_ = listener.Close()
	return true, nil
}

func bootstrapWindowsKernel(t *tray) (bool, error) {
	if t.windowsChildRunning() {
		trayLog("跳过内核启动：托盘此前启动的内核仍在运行")
		t.bootstrapNotice = "内核进程仍在运行，等待管理接口；未重复启动"
		return false, nil
	}
	// Reload the file for a manual retry, including any corrected port or token path.
	t.settings = loadSettings(t.settings.configPath, t.settings.adminOverride)
	t.cli.base, t.cli.token = "http://"+t.settings.adminAddr, t.settings.token
	started, err := tryWindowsBootstrap(t.settings, windowsBootOps{
		portFree: windowsPortFree, locateExe: os.Executable, stat: os.Stat,
		start: func(kernel, config string) error { return startWindowsKernel(t, kernel, config) },
	})
	if err != nil {
		t.bootstrapNotice = err.Error()
		// Native errors can include a local endpoint or path; keep only the decision in the log.
		decision, _, _ := strings.Cut(err.Error(), "：")
		trayLog("内核启动：%s", decision)
		return false, err
	}
	t.bootstrapNotice = "已请求启动内核，等待管理接口；如未就绪请检查配置并重试连接"
	trayLog("管理端口空闲：已无窗口启动同目录内核")
	return started, nil
}

func (t *tray) windowsChildRunning() bool {
	if t.kernelChild == nil {
		return false
	}
	select {
	case <-t.kernelChild.done:
		t.kernelChild = nil
		return false
	default:
		return true
	}
}

func startWindowsKernel(t *tray, kernel, config string) error {
	cmd := exec.Command(kernel, "-config", config)
	cmd.Dir = filepath.Dir(kernel)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	t.kernelChild = &kernelChild{process: cmd.Process, done: done}
	if err := rememberWindowsKernel(kernel, config, uint32(cmd.Process.Pid)); err != nil {
		trayLog("无法记录内核进程身份；重开托盘后不会尝试停止该进程")
	}
	go func() {
		err := cmd.Wait()
		close(done)
		if err != nil {
			trayLog("本托盘启动的内核已退出（非零退出状态）")
		} else {
			trayLog("本托盘启动的内核已退出")
		}
	}()
	return nil
}

// A plain tray exit leaves the child running. Remember only processes this tray
// launched, so a later tray can stop one without trusting a PID or name alone.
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

func rememberWindowsKernel(kernel, config string, pid uint32) error {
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

func stopRememberedWindowsKernel(kernel, config string) (bool, error) {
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

func stopWindowsKernel(t *tray) error {
	if t.windowsChildRunning() {
		child := t.kernelChild
		if err := child.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return errors.New("无法终止托盘启动的内核")
		}
		select {
		case <-child.done:
			return nil
		case <-time.After(5 * time.Second):
			return errors.New("等待内核进程退出超时")
		}
	}
	exe, exeErr := os.Executable()
	config, configErr := filepath.Abs(t.settings.configPath)
	if exeErr == nil && configErr == nil {
		if stopped, err := stopRememberedWindowsKernel(filepath.Join(filepath.Dir(exe), "linkgate.exe"), config); stopped || err != nil {
			return err
		}
	}
	if t.settings.configErr == nil && !t.settings.adminDisabled {
		if free, err := windowsPortFree(t.settings.adminListen); err == nil && free {
			return nil
		}
	}
	return errors.New("无法确认正在运行的内核归属，未停止；可选择退出托盘")
}
