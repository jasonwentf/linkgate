//go:build darwin

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

func init() { stopKernel = stopDarwinKernel }

func stopDarwinKernel(t *tray) error {
	executable, err := os.Executable()
	if err != nil || bundledKernel(executable) == "" {
		return fmt.Errorf("无法确认内核归属，未停止")
	}
	kernel, err := trayRealPath(bundledKernel(executable))
	if err != nil {
		return err
	}
	config, err := trayRealPath(t.settings.configPath)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	dir := darwinLaunchagentsDir
	if dir == "" {
		dir = filepath.Join(home, "Library", "LaunchAgents")
	}
	lock, err := os.OpenFile(filepath.Join(dir, "."+darwinLaunchdLabel+".install-lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("安装或卸载正在进行，未停止服务")
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return stopDarwinOwnedJob(t, kernel, config, darwinLaunchdLabel, runDarwinTrayCommand)
}

func stopDarwinOwnedJob(t *tray, kernel, config, label string, command func(string, ...string) ([]byte, error)) error {
	agent, loaded, err := queryDarwinTrayAgent(label, command)
	if err != nil {
		return fmt.Errorf("无法确认 launchd 服务归属：%w", err)
	}
	if !loaded {
		if kernelReachable(t.cli) {
			return fmt.Errorf("运行中的内核不属于当前 launchd 服务，未停止")
		}
		return nil
	}
	if err := verifyDarwinTrayOwner(agent, kernel, config, label); err != nil {
		return fmt.Errorf("launchd 服务属于其他安装或配置，未停止")
	}
	// Killing the PID alone would trigger KeepAlive. Boot out the verified job
	// instead, leaving its plist installed for the next explicit launch.
	target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + label
	if _, err := command("/bin/launchctl", "bootout", target); err != nil {
		return fmt.Errorf("停止 launchd 服务失败：%w", err)
	}
	return nil
}
