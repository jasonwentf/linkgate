package main

import (
	"fmt"
	"strings"
)

// 独立选项保持 runInstall 的跨平台双参数契约；其他平台忽略 Windows 专属选项。
var windowsInstall = struct {
	autostart bool
	tray      bool
	start     bool
	dryrun    bool
	openPanel bool
	preflight bool
	targetDir string
}{autostart: true, tray: true, start: true}

type windowsTask struct {
	UserID           string `json:"UserID"`
	Execute          string `json:"Execute"`
	Arguments        string `json:"Arguments"`
	WorkingDirectory string `json:"WorkingDirectory"`
	ActionCount      int    `json:"ActionCount"`
	LogonTrigger     bool   `json:"LogonTrigger"`
	LogonType        string `json:"LogonType"`
}

type windowsProcess struct {
	PID         int    `json:"PID"`
	Path        string `json:"Path"`
	CommandLine string `json:"CommandLine"`
	ConfigPath  string `json:"-"`
	OwnerSID    string `json:"OwnerSID"`
	SessionID   uint32 `json:"SessionID"`
}

func verifyWindowsProcessOwners(processes []windowsProcess, executable, sid string, session uint32, allowTaskSession bool) error {
	for _, p := range processes {
		if !sameWindowsPath(p.Path, executable) {
			continue
		}
		if sid == "" || p.OwnerSID != sid || (p.SessionID != session && !(allowTaskSession && p.SessionID == 0)) {
			return fmt.Errorf("同目录 Linkgate 进程属于其他用户或会话，或无法核验归属；未停止进程或修改启动项")
		}
	}
	return nil
}

func sameWindowsPath(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(strings.ReplaceAll(a, "/", `\`), strings.ReplaceAll(b, "/", `\`))
}

func verifyWindowsTask(task *windowsTask, sid, executable string) error {
	if task != nil && (task.UserID != sid || task.ActionCount != 1 || !sameWindowsPath(task.Execute, executable)) {
		return fmt.Errorf("Linkgate 计划任务属于其他用户或安装目录，未做修改；请先从原安装目录卸载")
	}
	return nil
}

func classifyWindowsProcesses(processes []windowsProcess, self int, executable, config string) (bool, error) {
	running := false
	for _, p := range processes {
		if p.PID == self {
			continue
		}
		if !sameWindowsPath(p.Path, executable) {
			return false, fmt.Errorf("检测到其他目录或无法核验路径的 Linkgate 内核。请先退出旧便携实例，再重试；未修改启动项")
		}
		if !sameWindowsPath(p.ConfigPath, config) {
			return false, fmt.Errorf("同目录内核使用其他配置或配置路径无法核验，请先停止旧实例再重试")
		}
		if running {
			return false, fmt.Errorf("同目录存在多个 Linkgate 内核，请先停止重复实例")
		}
		running = true
	}
	return running, nil
}

func configFromWindowsArgs(args []string, defaultPath string) string {
	if len(args) == 0 {
		return ""
	}
	config := defaultPath
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || !strings.HasPrefix(arg, "-") {
			break
		}
		if arg == "-config" || arg == "--config" {
			i++
			if i >= len(args) {
				return ""
			}
			config = args[i]
		} else if strings.HasPrefix(arg, "-config=") || strings.HasPrefix(arg, "--config=") {
			config = strings.SplitN(arg, "=", 2)[1]
		}
	}
	return config
}
