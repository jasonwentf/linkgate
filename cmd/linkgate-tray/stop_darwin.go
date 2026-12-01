//go:build darwin

package main

import (
	"fmt"
	"os"
	"strconv"
)

func init() { stopKernel = stopDarwinKernel }

func stopDarwinKernel(t *tray) error {
	agent, loaded, err := queryDarwinTrayAgent(darwinLaunchdLabel, runDarwinTrayCommand)
	if err != nil {
		return fmt.Errorf("无法确认 launchd 服务归属：%w", err)
	}
	if !loaded {
		if kernelReachable(t.cli) {
			return fmt.Errorf("运行中的内核不属于当前 launchd 服务，未停止")
		}
		return nil
	}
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
	if err := verifyDarwinTrayOwner(agent, kernel, config, darwinLaunchdLabel); err != nil {
		return fmt.Errorf("launchd 服务属于其他安装或配置，未停止")
	}
	// Killing the PID alone would trigger KeepAlive. Boot out the verified job
	// instead, leaving its plist installed for the next explicit launch.
	target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + darwinLaunchdLabel
	if _, err := runDarwinTrayCommand("/bin/launchctl", "bootout", target); err != nil {
		return fmt.Errorf("停止 launchd 服务失败：%w", err)
	}
	return nil
}
