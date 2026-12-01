//go:build windows

package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"linkgate/cmd/internal/winkernel"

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
	cmd := winkernel.Command(kernel, config)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	t.kernelChild = &kernelChild{process: cmd.Process, done: done}
	if err := winkernel.Remember(kernel, config, uint32(cmd.Process.Pid)); err != nil {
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
		if stopped, err := winkernel.StopRemembered(filepath.Join(filepath.Dir(exe), "linkgate.exe"), config); stopped || err != nil {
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
