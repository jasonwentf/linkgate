//go:build darwin && cgo

package main

/*
#include <libproc.h>
*/
import "C"

import (
	"bytes"
	"context"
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
	"unsafe"

	"linkgate/internal/app"
	"linkgate/internal/launchd"

	"golang.org/x/sys/unix"
)

var (
	errDarwinResumeOwner         = errors.New("无法确认后台登记属于这个 Linkgate。请从原来的安装位置打开 Linkgate，或请管理员检查后台服务。")
	errDarwinResumeConfig        = errors.New("无法确认保存的配置可以启动。请先检查配置，再从「应用程序」打开 Linkgate。")
	errDarwinResumeUninstall     = errors.New("后台服务已明确卸载，不会重新安装。若要重新使用，请按原安装方式重新安装。")
	errDarwinResumeDisabled      = errors.New("后台服务或管理接口已停用，未启动。若要重新使用，请先检查系统设置中的登录项与后台活动，或恢复管理接口。")
	errDarwinResumeBusy          = errors.New("后台服务正在启动、更新或更改。请稍等，再从「应用程序」打开 Linkgate。")
	errDarwinResumeConflict      = errors.New("可能还有旧版 Linkgate 正在运行，或配置中的端口不可用。请先退出手工启动的 Linkgate，或打开原来能用的面板；然后再试。没有停止任何程序。")
	errDarwinResumeMissing       = errors.New("找不到这个安装的后台登记。如果菜单栏提供「恢复后台服务」，可在那里恢复；否则请按原安装方式检查。")
	errDarwinResumeChanged       = errors.New("确认期间安装或配置有变化，未启动后台。请重新打开 Linkgate 再确认。")
	errDarwinResumeAlreadyLoaded = errors.New("LaunchAgent already loaded; wait for a verified connection")
	errDarwinResumeLaunch        = errors.New("系统没有确认后台已启动。请先查看菜单栏状态；没连接时，可稍后再次打开 Linkgate。")
)

// No marker of a prior stop is required. Confirming the current foreground
// request is not permission to recreate a registration, enable a disabled job,
// or act on a registration different from the one shown before confirmation.
type darwinResumeTarget struct {
	kernel, home, config, agents, label string
}

type darwinResumeSnapshot struct {
	binary                os.FileInfo
	config, marker, plist []byte
}

type darwinResumeOps struct {
	command     launchd.Command
	lock        func(func() error) error
	read        func(string) ([]byte, error)
	binary      func(string) (os.FileInfo, error)
	job         func() (bool, error)
	disabled    func() (bool, error)
	processFree func(os.FileInfo) bool
	portsFree   func([]string) bool
	updating    func(string) (bool, error)
}

func productionDarwinResume(t *tray) (func(context.Context, *darwinResumeSnapshot) (*darwinResumeSnapshot, error), error) {
	// Overrides are presentation/diagnostic tools, never startup authority.
	if len(os.Args) != 1 || t.settings.adminOverride != "" || os.Getenv("LINKGATE_ADMIN") != "" || os.Getenv("LINKGATE_TOKEN") != "" {
		return nil, errDarwinResumeOwner
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, errDarwinResumeOwner
	}
	home, homeErr := os.UserHomeDir()
	exe, err = filepath.EvalSymlinks(exe)
	kernel := bundledKernel(exe)
	config, configErr := filepath.Abs(t.settings.configPath)
	if err != nil || homeErr != nil || kernel == "" || !stableDarwinBundle(kernel, home) || configErr != nil {
		return nil, errDarwinResumeOwner
	}
	agents := darwinLaunchagentsDir
	if agents == "" {
		agents = filepath.Join(home, "Library", "LaunchAgents")
	}
	target := darwinResumeTarget{kernel: kernel, home: home, config: config, agents: agents, label: darwinLaunchdLabel}
	return func(ctx context.Context, confirmed *darwinResumeSnapshot) (*darwinResumeSnapshot, error) {
		command := func(name string, args ...string) ([]byte, error) { return darwinUpdateCommand(ctx, name, args...) }
		domain := "gui/" + strconv.Itoa(os.Getuid())
		return target.run(ctx, darwinResumeOps{
			command: command,
			lock: func(fn func() error) error {
				if _, err := darwinUpdateOwned(agents, true); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return errDarwinResumeMissing
					}
					return errDarwinResumeOwner
				}
				return withDarwinTrayInstallLock(agents, target.label, fn)
			},
			read:   readDarwinResumeFile,
			binary: darwinResumeBinary,
			job: func() (bool, error) {
				if err := launchd.CheckGUI(command); err != nil {
					return false, err
				}
				_, loaded, err := launchd.ReadJob(command, domain+"/"+target.label)
				return loaded, err
			},
			disabled: func() (bool, error) {
				out, err := command("/bin/launchctl", "print-disabled", domain)
				if err != nil {
					return false, err
				}
				return darwinResumeDisabled(out, target.label)
			},
			processFree: func(binary os.FileInfo) bool { return darwinResumeProcessFree(os.Getuid(), binary) },
			portsFree:   darwinResumePortsFree,
			updating: func(dataDir string) (bool, error) {
				journal, err := app.ReadUpdateJournal(dataDir)
				if journal == nil || err != nil {
					return false, err
				}
				return (trayUpdateStatus{Transaction: &app.UpdateTransactionStatus{Phase: journal.Phase}}).installing(), nil
			},
		}, confirmed, domain)
	}, nil
}

func (target darwinResumeTarget) run(ctx context.Context, ops darwinResumeOps, confirmed *darwinResumeSnapshot, domain string) (*darwinResumeSnapshot, error) {
	plistPath := filepath.Join(target.agents, target.label+".plist")
	markerPath := filepath.Join(filepath.Dir(target.config), "."+target.label+".install-state")
	var snapshot darwinResumeSnapshot
	err := ops.lock(func() error {
		var err error
		snapshot.marker, err = ops.read(markerPath)
		switch {
		case errors.Is(err, os.ErrNotExist): // Older releases need not have a marker.
		case err != nil:
			return errDarwinResumeOwner
		case strings.TrimSpace(string(snapshot.marker)) == "uninstalled":
			return errDarwinResumeUninstall
		case strings.TrimSpace(string(snapshot.marker)) != "installed":
			return errDarwinResumeOwner
		}
		snapshot.plist, err = ops.read(plistPath)
		if errors.Is(err, os.ErrNotExist) {
			return errDarwinResumeMissing
		}
		if err != nil || !target.validPlist(ctx, snapshot.plist) {
			return errDarwinResumeOwner
		}
		snapshot.binary, err = ops.binary(target.kernel)
		if err != nil {
			return errDarwinResumeOwner
		}
		snapshot.config, err = ops.read(target.config)
		if err != nil {
			return errDarwinResumeConfig
		}
		if confirmed != nil && (!os.SameFile(snapshot.binary, confirmed.binary) ||
			!bytes.Equal(snapshot.config, confirmed.config) || !bytes.Equal(snapshot.marker, confirmed.marker) || !bytes.Equal(snapshot.plist, confirmed.plist)) {
			return errDarwinResumeChanged
		}
		cfg, err := app.Parse(snapshot.config)
		if err != nil {
			return errDarwinResumeConfig
		}
		if cfg.Admin.Disabled {
			return errDarwinResumeDisabled
		}
		if _, err := normalizeDarwinAdmin(cfg.Admin.Listen); err != nil {
			return errDarwinResumeConfig
		}
		if updating, err := ops.updating(cfg.DataDir); err != nil || updating {
			return errDarwinResumeBusy
		}
		if loaded, err := ops.job(); err != nil {
			return errDarwinResumeOwner
		} else if loaded {
			return errDarwinResumeAlreadyLoaded
		}
		if disabled, err := ops.disabled(); err != nil {
			return errDarwinResumeOwner
		} else if disabled {
			return errDarwinResumeDisabled
		}
		ports := []string{cfg.Admin.Listen}
		for _, g := range cfg.Groups {
			ports = append(ports, g.Listen)
		}
		if !ops.processFree(snapshot.binary) || !ops.portsFree(ports) {
			return errDarwinResumeConflict
		}
		if confirmed == nil {
			return nil
		}
		// Never bootout, reinstall, enable, rewrite or retry a launchd mutation.
		if _, err := ops.command("/bin/launchctl", "bootstrap", domain, plistPath); err != nil {
			return errDarwinResumeLaunch
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func (target darwinResumeTarget) validPlist(ctx context.Context, data []byte) bool {
	// Plists installed by the App (including 0.4.15-dev) have this shape.
	// Unknown launchd keys could change what gets executed and under which UID.
	cmd := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		return false
	}
	var p struct {
		Label, Program, ProcessType, StandardOutPath, StandardErrorPath string
		ProgramArguments                                                []string
		EnvironmentVariables                                            map[string]string
		RunAtLoad, KeepAlive                                            bool
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	dec.DisallowUnknownFields()
	if dec.Decode(&p) != nil {
		return false
	}
	log := filepath.Join(filepath.Dir(target.config), "kernel.log")
	return p.Label == target.label && (p.Program == "" || p.Program == target.kernel) &&
		slices.Equal(p.ProgramArguments, []string{target.kernel, "-config", target.config}) &&
		len(p.EnvironmentVariables) == 2 && p.EnvironmentVariables["HOME"] == target.home && p.EnvironmentVariables["LINKGATE_CONFIG"] == target.config &&
		p.RunAtLoad && p.KeepAlive && p.ProcessType == "Background" && p.StandardOutPath == log && p.StandardErrorPath == log
}

func readDarwinResumeFile(path string) ([]byte, error) {
	f, err := darwinUpdateOpen(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err == nil && len(data) == limit {
		err = fmt.Errorf("file too large")
	}
	return data, err
}

func darwinResumeBinary(path string) (os.FileInfo, error) {
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return nil, errDarwinResumeOwner
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != 0 && st.Uid != uint32(os.Getuid()) || info.Mode().Perm()&022 != 0 || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
		return nil, errDarwinResumeOwner
	}
	return info, nil
}

func darwinResumeDisabled(out []byte, label string) (bool, error) {
	body, ok := strings.CutPrefix(strings.TrimSpace(string(out)), "disabled services = {")
	if !ok {
		return false, errDarwinResumeOwner
	}
	body, ok = strings.CutSuffix(body, "}")
	if !ok {
		return false, errDarwinResumeOwner
	}
	seen, disabled := false, false
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimSpace(line), " => ")
		if !ok {
			return false, errDarwinResumeOwner
		}
		key, err := strconv.Unquote(key)
		if err != nil || key == "" {
			return false, errDarwinResumeOwner
		}
		if key != label {
			continue
		}
		if seen {
			return false, errDarwinResumeOwner
		}
		seen = true
		switch value {
		case "disabled", "true":
			disabled = true
		case "enabled", "false":
		default:
			return false, errDarwinResumeOwner
		}
	}
	return disabled, nil
}

func darwinResumeProcessFree(uid int, kernel os.FileInfo) bool {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil || len(procs) == 0 {
		return false
	}
	return noDarwinResumeKernel(procs, uint32(uid), os.Getpid(), kernel, func(pid int) string {
		var buf [C.PROC_PIDPATHINFO_MAXSIZE]byte
		n := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf)))
		if n <= 0 || int(n) >= len(buf) {
			return ""
		}
		return string(bytes.TrimRight(buf[:n], "\x00"))
	})
}

func noDarwinResumeKernel(procs []unix.KinfoProc, uid uint32, self int, kernel os.FileInfo, path func(int) string) bool {
	selfSeen := false
	for _, p := range procs {
		pid := int(p.Proc.P_pid)
		if p.Eproc.Ucred.Uid != uid || pid <= 0 {
			continue
		}
		if pid == self {
			selfSeen = true
			continue
		}
		name := strings.ToLower(string(bytes.TrimRight(p.Proc.P_comm[:], "\x00")))
		executable := path(pid)
		base := strings.ToLower(filepath.Base(executable))
		// The kernel name in the process table survives replacing the app on disk.
		// Never trust argv, open listeners, or a potentially unrelated new file at
		// the old path as proof of absence. Compare file identity as an extra check
		// for a hard-linked executable with a different name.
		if (strings.Contains(name, "linkgate") || strings.Contains(base, "linkgate")) && base != "linkgate-tray" {
			return false
		}
		if kernel != nil && executable != "" {
			if info, err := os.Stat(executable); err == nil && os.SameFile(info, kernel) {
				return false
			}
		}
	}
	return selfSeen
}

func darwinResumePortsFree(addresses []string) bool {
	for i, addr := range addresses {
		probe := darwinExclusiveBind
		if darwinLiteralLoopback(addr) {
			probe = darwinResumeBind
		}
		if darwinPortUnavailableFor(addr, i > 0, probe) {
			return false
		}
	}
	return true
}
