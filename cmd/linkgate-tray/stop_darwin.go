//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func init() {
	prepareStopKernel = prepareDarwinStop
	confirmStopKernel = confirmDarwinStop
}

const darwinStopPrompt = `try
	set answer to display alert "停止转发并退出菜单栏？" message "正在转发的请求可能中断，新请求将无法通过。此操作不会卸载后台服务；如果保留登录登记，下次登录仍可能启动。若只想关闭菜单栏，请取消并选择‘退出托盘’。" as warning buttons {"取消", "停止转发"} default button "取消" cancel button "取消" giving up after 60
	if gave up of answer is false and button returned of answer is "停止转发" then return "stop"
	return "cancel"
on error number -128
	return "cancel"
end try`

func confirmDarwinStop(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 65*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", darwinStopPrompt).Output()
	if err != nil {
		return false, fmt.Errorf("无法显示停止确认: %w", err)
	}
	switch strings.TrimSpace(string(out)) {
	case "stop":
		return true, nil
	case "cancel":
		return false, nil
	default:
		return false, fmt.Errorf("停止确认结果无效，未停止转发")
	}
}

func prepareDarwinStop(ctx context.Context, t *tray) (func() error, error) {
	config := t.settings.configPath
	identify := func() (darwinAdminIdentity, error) {
		timeout, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return productionDarwinAdminIdentity(timeout, config)
	}
	return prepareDarwinStopTarget(identify, func(fn func() error) error {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir := darwinLaunchagentsDir
		if dir == "" {
			dir = filepath.Join(home, "Library", "LaunchAgents")
		}
		lock, err := os.OpenFile(filepath.Join(dir, "."+darwinLaunchdLabel+".install-lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
		if err != nil {
			return err
		}
		defer lock.Close()
		info, err := lock.Stat()
		if err != nil {
			return err
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != os.Getuid() || st.Nlink != 1 || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
			return fmt.Errorf("安装锁归属未核实，未停止")
		}
		if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return fmt.Errorf("安装或卸载正在进行，未停止服务")
		}
		return fn()
	}, func() error {
		_, err := runDarwinTrayCommand("/bin/launchctl", "bootout", "gui/"+strconv.Itoa(os.Getuid())+"/"+darwinLaunchdLabel)
		return err
	})
}

func prepareDarwinStopTarget(identify func() (darwinAdminIdentity, error), locked func(func() error) error, stop func() error) (func() error, error) {
	target, err := identify()
	if err != nil {
		return nil, err
	}
	if target.process.Instance == "" {
		return nil, fmt.Errorf("无法确认内核进程代，未停止")
	}
	return func() error {
		return locked(func() error {
			current, err := identify()
			if err != nil {
				return err
			}
			if current != target {
				return fmt.Errorf("确认期间后台进程已变化，未停止")
			}
			return stop()
		})
	}, nil
}

func stopDarwinOwnedJob(t *tray, kernel, config, label string, command func(string, ...string) ([]byte, error)) error {
	agent, loaded, err := queryDarwinTrayAgent(label, command)
	if err != nil {
		return fmt.Errorf("无法确认 launchd 服务归属：%w", err)
	}
	if !loaded {
		if t.bootstrapPortUnavailable(darwinPortUnavailable) {
			return fmt.Errorf("运行中的内核不属于当前 launchd 服务，未停止")
		}
		return nil
	}
	if err := verifyDarwinTrayOwner(agent, kernel, config, label); err != nil {
		return fmt.Errorf("launchd 服务属于其他安装或配置，未停止")
	}
	return nil
}
