//go:build darwin

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

func init() {
	prepareStopKernel = prepareDarwinStop
	confirmStopKernel = func(ctx context.Context) (bool, error) { return confirmDarwinStopDialog(ctx) }
}

// Fail closed if a native dialog provider is unavailable.
var confirmDarwinStopDialog = func(context.Context) (bool, error) {
	return false, fmt.Errorf("无法显示停止确认")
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
