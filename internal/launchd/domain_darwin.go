//go:build darwin

// Package launchd checks that implicit launchctl queries address the GUI domain
// that Linkgate uses for explicit bootstrap, kickstart and bootout operations.
package launchd

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

type Command func(string, ...string) ([]byte, error)

func CheckGUI(command Command) error {
	return checkGUI(command, os.Getuid(), os.Geteuid())
}

func checkGUI(command Command, uid, euid int) error {
	invalid := func(detail string) error {
		return fmt.Errorf("launchd 域不匹配：%s；请以当前用户从 macOS 图形会话运行，未修改服务", detail)
	}
	if uid == 0 || euid == 0 || uid != euid {
		return invalid("不支持 root 或切换身份的进程")
	}
	output, err := command("/bin/launchctl", "manageruid")
	if err != nil {
		return invalid("无法查询 manageruid")
	}
	managerUID, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil || managerUID != uid {
		return invalid("manageruid 与当前用户不一致")
	}
	output, err = command("/bin/launchctl", "managername")
	if err != nil || strings.TrimSpace(string(output)) != "Aqua" {
		return invalid("managername 不是 Aqua")
	}
	return nil
}
