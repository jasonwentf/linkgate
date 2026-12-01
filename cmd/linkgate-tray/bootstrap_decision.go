//go:build darwin || windows

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type kernelChild struct {
	process *os.Process
	done    <-chan struct{}
}

type windowsBootOps struct {
	portFree  func(string) (bool, error)
	locateExe func() (string, error)
	stat      func(string) (os.FileInfo, error)
	start     func(string, string) error
}

func tryWindowsBootstrap(settings localSettings, ops windowsBootOps) (bool, error) {
	if settings.configErr != nil {
		return false, errors.New("无法读取配置，未启动内核")
	}
	if settings.adminDisabled {
		return false, errors.New("配置已禁用管理接口，未启动内核")
	}
	free, err := ops.portFree(settings.adminListen)
	if err != nil {
		return false, fmt.Errorf("无法确认管理端口空闲，未启动内核：%w", err)
	}
	if !free {
		return false, errors.New("管理端口已被占用，未启动内核；请检查是否已有实例运行")
	}
	trayExe, err := ops.locateExe()
	if err != nil {
		return false, errors.New("无法定位托盘程序，未启动内核")
	}
	kernel := filepath.Join(filepath.Dir(trayExe), "linkgate.exe")
	info, err := ops.stat(kernel)
	if err != nil || !info.Mode().IsRegular() {
		return false, errors.New("托盘同目录找不到可用的 linkgate.exe，未启动内核")
	}
	config, err := filepath.Abs(settings.configPath)
	if err != nil {
		return false, errors.New("无法定位配置文件，未启动内核")
	}
	if err := ops.start(kernel, config); err != nil {
		return false, fmt.Errorf("无法启动内核：%w", err)
	}
	return true, nil
}
