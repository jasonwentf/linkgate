package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func windowsFlagExplicit(flags *flag.FlagSet, names ...string) bool {
	found := false
	flags.Visit(func(f *flag.Flag) {
		for _, name := range names {
			if f.Name == name {
				found = true
			}
		}
	})
	return found
}

type windowsInstallMetadata struct {
	Config    string
	Autostart *bool
	Tray      *bool
}

func readWindowsInstallMetadata(directory string) (*windowsInstallMetadata, error) {
	data, err := os.ReadFile(filepath.Join(directory, "install-state.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state *windowsInstallMetadata
	// Windows PowerShell 5.1 writes a BOM with Set-Content -Encoding UTF8.
	if err := json.Unmarshal(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), &state); err != nil {
		return nil, err
	}
	if state == nil {
		return nil, fmt.Errorf("安装状态不是 JSON 对象")
	}
	return state, nil
}

func verifyWindowsStartupMigration(directory string, task *windowsTask, trayTarget string, explicit bool) error {
	if explicit {
		return nil
	}
	old, err := readWindowsInstallMetadata(directory)
	if err != nil {
		return fmt.Errorf("无法确认旧安装的自启选项；请显式指定 -install-tray=true 或 -install-autostart=false 后重试，未修改旧安装: %w", err)
	}
	if old != nil && (old.Autostart == nil || old.Tray == nil) {
		return fmt.Errorf("旧安装的自启选项不完整；请显式指定 -install-tray=true 或 -install-autostart=false 后重试，未修改旧安装")
	}
	incompatible := task != nil && task.LogonTrigger && trayTarget == ""
	if old != nil {
		incompatible = *old.Autostart && !*old.Tray
	}
	if incompatible {
		return fmt.Errorf("旧安装启用了无托盘登录自启；新模型需要用托盘启动内核。请显式指定 -install-tray=true 或 -install-autostart=false 后重试，未修改旧安装")
	}
	return nil
}

const windowsTrayRegistration = "tray-supervised"

func validateWindowsStartup(autostart, tray bool) error {
	if autostart && !tray {
		return fmt.Errorf("新模型下内核由托盘拉起，不开托盘则登录后无内核，当前版本不支持无托盘登录自启。请启用托盘或取消登录自启后重试；未修改启动项或计划任务")
	}
	return nil
}

// The callback re-checks the live task before disabling it. No task means no mutation.
func cleanupWindowsLegacyTask(task *windowsTask, sid, executable string, remove func(*windowsTask) error) error {
	if err := verifyWindowsTask(task, sid, executable); err != nil {
		return err
	}
	if task == nil {
		return nil
	}
	return remove(task)
}
