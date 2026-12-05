//go:build darwin

package main

/*
#include <libproc.h>
*/
import "C"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"linkgate/internal/app"

	"golang.org/x/sys/unix"
)

var (
	errDarwinUpdateProcessGone      = errors.New("launchd process already exited")
	errDarwinUpdateProcessUnsettled = errors.New("launchd process identity not ready")
	errDarwinUpdateProcessMismatch  = errors.New("LaunchAgent 进程的实际执行路径或用户不匹配")
)

type darwinUpdatePlist struct {
	darwinTrayAgent
	EnvironmentVariables         map[string]string
	RunAtLoad                    bool
	BundleProgram, RootDirectory string
}

type darwinUpdateRuntime struct {
	kernel, tray             app.UpdateProcessIdentity
	kernelLoaded, trayLoaded bool
}

func (s darwinUpdateRuntime) components() []app.UpdateComponentState {
	return []app.UpdateComponentState{{Name: "kernel", Running: s.kernel.PID > 0}, {Name: "tray", Running: s.tray.PID > 0}}
}

func darwinUpdateCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return out, nil
}

func darwinUpdateAbsent(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && (exit.ExitCode() == 3 || exit.ExitCode() == 113)
}

func darwinUpdateOwned(path string, dir bool) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&0o022 != 0 ||
		(dir && !info.IsDir()) || (!dir && !info.Mode().IsRegular()) {
		return nil, fmt.Errorf("更新路径的类型、权限或归属不匹配")
	}
	return info, nil
}

func darwinUpdateRegular(path string, executable bool) (os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("更新路径不是绝对路径")
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(path)); err != nil || parent != filepath.Dir(path) {
		return nil, fmt.Errorf("更新路径包含符号链接或目录不存在")
	}
	info, err := darwinUpdateOwned(path, false)
	if err == nil && executable && info.Mode().Perm()&0o100 == 0 {
		return nil, fmt.Errorf("更新路径不是可执行文件")
	}
	return info, err
}

func darwinUpdateOpen(path string) (*os.File, error) {
	info, err := darwinUpdateRegular(path, false)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		f.Close()
		return nil, fmt.Errorf("文件在核验过程中变化")
	}
	return f, nil
}

func darwinUpdateSyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func darwinUpdateWrite(path string, src io.Reader, perm os.FileMode, expected ...app.UpdateFile) error {
	dir := filepath.Dir(path)
	if _, err := darwinUpdateOwned(dir, true); err != nil {
		return err
	}
	if _, err := darwinUpdateRegular(path, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	f, err := os.CreateTemp(dir, ".linkgate-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // This invocation created the scratch file.
	hash := sha256.New()
	dest := io.Writer(f)
	if len(expected) > 0 {
		dest = io.MultiWriter(f, hash)
	}
	n, writeErr := io.Copy(dest, src)
	if len(expected) > 0 && (n != expected[0].Size || fmt.Sprintf("%x", hash.Sum(nil)) != expected[0].SHA256) {
		writeErr = errors.Join(writeErr, fmt.Errorf("复制内容与已校验摘要不符，未替换目标文件"))
	}
	err = errors.Join(writeErr, f.Chmod(perm), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return darwinUpdateSyncDir(dir)
}

func darwinUpdateCopy(src, dest string, mode os.FileMode, expected ...app.UpdateFile) error {
	f, err := darwinUpdateOpen(src)
	if err != nil {
		return err
	}
	defer f.Close()
	return darwinUpdateWrite(dest, f, mode, expected...)
}

func darwinUpdateRemove(path string) error {
	if _, err := darwinUpdateRegular(path, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return darwinUpdateSyncDir(filepath.Dir(path))
}

func (u *darwinManualUpdate) readPlist(path string) (darwinUpdatePlist, error) {
	var p darwinUpdatePlist
	f, err := darwinUpdateOpen(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil || len(data) == 1<<20 {
		return p, fmt.Errorf("无法读取 LaunchAgent plist")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.Output()
	if err != nil || json.Unmarshal(output, &p) != nil {
		return p, fmt.Errorf("无法解析 LaunchAgent plist")
	}
	return p, nil
}

func (u *darwinManualUpdate) verifyPlist(p darwinUpdatePlist, label, binary string, kernel bool) error {
	args := p.ProgramArguments
	if p.Label != label || len(args) == 0 || args[0] != binary || (p.Program != "" && p.Program != binary) ||
		!p.RunAtLoad || p.RootDirectory != "" || p.BundleProgram != "" ||
		(p.EnvironmentVariables["HOME"] != "" && p.EnvironmentVariables["HOME"] != u.home) ||
		p.EnvironmentVariables["LINKGATE_ADMIN"] != "" || p.EnvironmentVariables["LINKGATE_TOKEN"] != "" {
		return fmt.Errorf("LaunchAgent 不属于受支持的手工安装，请使用原安装渠道更新")
	}
	if env := p.EnvironmentVariables["LINKGATE_CONFIG"]; env != "" && env != u.config {
		return fmt.Errorf("LaunchAgent 的配置路径不匹配")
	}
	if slices.Equal(args, []string{binary, "-config", u.config}) || (!kernel && len(args) == 1 &&
		(p.EnvironmentVariables["LINKGATE_CONFIG"] == u.config || u.config == filepath.Join(u.home, ".linkgate", "config.yaml"))) {
		return nil
	}
	return fmt.Errorf("LaunchAgent 的启动参数或配置不匹配")
}

// Read only identity fields from launchctl print, targeting the explicit GUI domain.
func (u *darwinManualUpdate) job(ctx context.Context, label string, plist darwinUpdatePlist) (app.UpdateProcessIdentity, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for {
		proc, loaded, err := u.readJob(ctx, label, plist)
		// launchd can publish the child PID before exec or setuid completes.
		// Retry only inspection: no ownership is accepted until both match.
		if !errors.Is(err, errDarwinUpdateProcessUnsettled) && !errors.Is(err, errDarwinUpdateProcessMismatch) {
			return proc, loaded, err
		}
		if waitErr := darwinUpdateWait(ctx, 35*time.Millisecond); waitErr != nil {
			return proc, loaded, fmt.Errorf("无法核验 LaunchAgent 进程身份: %w", errors.Join(err, waitErr))
		}
	}
}

func (u *darwinManualUpdate) readJob(ctx context.Context, label string, plist darwinUpdatePlist) (app.UpdateProcessIdentity, bool, error) {
	var empty app.UpdateProcessIdentity
	data, err := u.command(ctx, "/bin/launchctl", "print", u.domain()+"/"+label)
	if darwinUpdateAbsent(err) {
		return empty, false, nil
	}
	if err != nil {
		return empty, false, err
	}
	var path, program, section, config string
	var argv []string
	var pid int
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "\t\t") {
			value := strings.TrimPrefix(line, "\t\t")
			switch section {
			case "args":
				argv = append(argv, value)
			case "env":
				if v, ok := strings.CutPrefix(value, "LINKGATE_CONFIG => "); ok {
					config = v
				}
				if strings.HasPrefix(value, "LINKGATE_ADMIN => ") || strings.HasPrefix(value, "LINKGATE_TOKEN => ") {
					return empty, false, fmt.Errorf("当前 LaunchAgent 的管理接口或令牌设置不一致")
				}
			}
			continue
		}
		section = ""
		switch {
		case line == "\targuments = {":
			section = "args"
		case line == "\tenvironment = {" || line == "\tinherited environment = {":
			section = "env"
		case strings.HasPrefix(line, "\tpath = "):
			path = strings.TrimPrefix(line, "\tpath = ")
		case strings.HasPrefix(line, "\tprogram = "):
			program = strings.TrimPrefix(line, "\tprogram = ")
		case strings.HasPrefix(line, "\tpid = "):
			pid, err = strconv.Atoi(strings.TrimPrefix(line, "\tpid = "))
			if err != nil || pid <= 0 {
				return empty, false, fmt.Errorf("无法解析 LaunchAgent 进程身份")
			}
		}
	}
	if path != u.plist(label) || !slices.Equal(argv, plist.ProgramArguments) || program != plist.ProgramArguments[0] ||
		(config != "" && config != u.config) || (len(argv) == 1 && config == "" && u.config != filepath.Join(u.home, ".linkgate", "config.yaml")) {
		return empty, false, fmt.Errorf("当前 LaunchAgent 的注册来源、启动参数或配置不匹配")
	}
	if pid == 0 {
		return empty, true, nil
	}
	proc, err := darwinUpdateProcess(pid, program)
	if errors.Is(err, errDarwinUpdateProcessGone) {
		return empty, true, nil
	}
	return proc, true, err
}

func darwinUpdateBirth(pid int) (string, uint32, error) {
	processes, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if errors.Is(err, unix.ESRCH) || (err == nil && len(processes) == 0) {
		return "", 0, errDarwinUpdateProcessGone
	}
	if err != nil {
		return "", 0, err
	}
	if len(processes) != 1 || int(processes[0].Proc.P_pid) != pid {
		return "", 0, fmt.Errorf("无法核验进程身份")
	}
	p := processes[0]
	if p.Proc.P_stat == 5 { // SZOMB: the process has stopped executing.
		return "", 0, errDarwinUpdateProcessGone
	}
	born := p.Proc.P_starttime
	if born.Sec <= 0 {
		return "", 0, errDarwinUpdateProcessUnsettled
	}
	return fmt.Sprintf("%d:%d:%d", pid, born.Sec, born.Usec), p.Eproc.Pcred.P_ruid, nil
}

func darwinUpdateProcess(pid int, path string) (app.UpdateProcessIdentity, error) {
	var empty app.UpdateProcessIdentity
	instance, uid, err := darwinUpdateBirth(pid)
	if err != nil {
		return empty, err
	}
	var buf [C.PROC_PIDPATHINFO_MAXSIZE]byte
	n := int(C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf))))
	second, _, err := darwinUpdateBirth(pid)
	if err != nil {
		return empty, err
	}
	if instance != second {
		return empty, errDarwinUpdateProcessGone
	}
	if n <= 0 && uid == uint32(os.Getuid()) {
		return empty, errDarwinUpdateProcessUnsettled
	}
	if n <= 0 || n >= len(buf) || string(bytes.TrimRight(buf[:n], "\x00")) != path || uid != uint32(os.Getuid()) {
		return empty, errDarwinUpdateProcessMismatch
	}
	return app.UpdateProcessIdentity{PID: pid, Instance: instance, Owner: strconv.FormatUint(uint64(uid), 10), Executable: path}, nil
}

func (u *darwinManualUpdate) inspect(ctx context.Context) (darwinUpdateRuntime, error) {
	var state darwinUpdateRuntime
	for _, dir := range []string{u.binDir, u.agentDir} {
		if _, err := darwinUpdateOwned(dir, true); err != nil {
			return state, err
		}
	}
	for _, name := range []string{"linkgate", "linkgate-tray"} {
		if _, err := darwinUpdateRegular(u.binary(name), true); err != nil {
			return state, fmt.Errorf("二进制不在当前用户的手工安装路径，请使用原安装渠道")
		}
	}
	for _, part := range []struct {
		label, name string
		kernel      bool
		proc        *app.UpdateProcessIdentity
		loaded      *bool
	}{
		{u.kernelLabel, "linkgate", true, &state.kernel, &state.kernelLoaded},
		{u.trayLabel, "linkgate-tray", false, &state.tray, &state.trayLoaded},
	} {
		p, err := u.readPlist(u.plist(part.label))
		if err != nil {
			return state, err
		}
		if err := u.verifyPlist(p, part.label, u.binary(part.name), part.kernel); err != nil {
			return state, err
		}
		*part.proc, *part.loaded, err = u.job(ctx, part.label, p)
		if err != nil {
			return state, err
		}
	}
	return state, nil
}

func (u *darwinManualUpdate) checkListener(ctx context.Context, process app.UpdateProcessIdentity) error {
	// Refuse an ambiguous port even if a second listener uses another local IP.
	out, err := u.command(ctx, "/usr/sbin/lsof", "-nP", "-a", "-iTCP:"+u.port, "-sTCP:LISTEN", "-Fpn")
	if err != nil || !darwinUpdateListenerOwned(out, process.PID, strings.TrimPrefix(u.base, "http://"), u.port) {
		return fmt.Errorf("管理端口不由唯一的本安装内核进程监听")
	}
	current, err := darwinUpdateProcess(process.PID, process.Executable)
	if err != nil || current != process {
		return fmt.Errorf("核验管理端口时内核进程已变化")
	}
	return nil
}

func darwinUpdateListenerOwned(out []byte, pid int, endpoint, port string) bool {
	wantPID := "p" + strconv.Itoa(pid)
	seenPID, bound := false, false
	for _, field := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(field, "p") {
			if field != wantPID {
				return false
			}
			seenPID = true
		} else if seenPID && (field == "n"+endpoint || field == "n*:"+port) {
			bound = true
		}
	}
	return bound
}

func (u *darwinManualUpdate) bootout(ctx context.Context, label string) error {
	_, err := u.command(ctx, "/bin/launchctl", "bootout", u.domain()+"/"+label)
	if err == nil || darwinUpdateAbsent(err) {
		return nil
	}
	// A job exiting during bootout can make launchctl report a generic
	// error. Treat it as stopped only if a new query confirms absence.
	if _, printErr := u.command(ctx, "/bin/launchctl", "print", u.domain()+"/"+label); darwinUpdateAbsent(printErr) {
		return nil
	}
	return err
}

func (u *darwinManualUpdate) stop(ctx context.Context, current darwinUpdateRuntime) error {
	if current.trayLoaded {
		if err := u.bootout(ctx, u.trayLabel); err != nil {
			return err
		}
	}
	if current.kernelLoaded {
		if err := u.bootout(ctx, u.kernelLabel); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, p := range []app.UpdateProcessIdentity{current.tray, current.kernel} {
		for p.PID > 0 {
			birth, _, err := darwinUpdateBirth(p.PID)
			if errors.Is(err, errDarwinUpdateProcessGone) || (err == nil && birth != p.Instance) {
				break
			}
			if err != nil && !errors.Is(err, errDarwinUpdateProcessUnsettled) {
				return err
			}
			if err := darwinUpdateWait(ctx, 100*time.Millisecond); err != nil {
				return fmt.Errorf("旧进程未退出，未替换正在运行的文件: %w", err)
			}
		}
	}
	state, err := u.inspect(ctx)
	if err != nil || state.kernelLoaded || state.trayLoaded {
		return fmt.Errorf("无法确认两个 LaunchAgent 都已退出")
	}
	return nil
}

func (u *darwinManualUpdate) bootstrap(ctx context.Context, label string) error {
	_, err := u.command(ctx, "/bin/launchctl", "bootstrap", u.domain(), u.plist(label))
	return err
}

func (u *darwinManualUpdate) waitComponent(ctx context.Context, label string, p darwinUpdatePlist) (app.UpdateProcessIdentity, error) {
	for {
		proc, loaded, err := u.job(ctx, label, p)
		if err != nil || !loaded {
			return proc, fmt.Errorf("无法核验新启动的 LaunchAgent: %w", errors.Join(err, ctx.Err()))
		}
		if proc.PID != 0 {
			return proc, nil
		}
		if err := darwinUpdateWait(ctx, 100*time.Millisecond); err != nil {
			return proc, err
		}
	}
}
