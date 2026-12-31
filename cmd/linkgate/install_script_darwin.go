//go:build darwin

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"linkgate/internal/app"
	"linkgate/internal/launchd"

	"golang.org/x/sys/unix"
)

const darwinScriptTrayLabel = "dev.linkgate.tray"

func scriptChannelReceipt(config string) string { return config + ".linkgate-script-channel" }
func scriptChannelContents(config string) []byte {
	return []byte("linkgate-script-channel-v1\n" + config + "\n")
}
func scriptChannelReleased(config string) []byte {
	return []byte("linkgate-script-released-to-app-v1\n" + config + "\n")
}

type scriptInstallOps struct {
	command  darwinCommand
	checkGUI func() error
	query    func(string) (launchd.Job, bool, error)
	process  func(int, string) (string, error)
	wait     func(context.Context) error
	write    func(string, []byte, os.FileMode) error
	remove   func(string) error
}

func runDarwinScriptInstall(home, prefix, stagedTray string, uninstall bool) error {
	command := runDarwinCommand
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return fmt.Errorf("无法核验当前用户主目录: %w", err)
	}
	actualHome, err := filepath.EvalSymlinks(account.HomeDir)
	if err != nil {
		return err
	}
	givenHome, err := filepath.EvalSymlinks(home)
	if err != nil || givenHome != actualHome {
		return errors.New("HOME 不属于当前用户，未修改服务")
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	ops := scriptInstallOps{
		command: command, checkGUI: func() error { return launchd.CheckGUI(launchd.Command(command)) },
		query: func(label string) (launchd.Job, bool, error) {
			return launchd.ReadJob(launchd.Command(command), domain+"/"+label)
		},
		write: writeDarwinFile, remove: os.Remove,
		process: func(pid int, executable string) (string, error) {
			return inspectScriptProcess(command, scriptProcessBirth, pid, executable)
		},
		wait: func(ctx context.Context) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(100 * time.Millisecond):
				return nil
			}
		},
	}
	stagedKernel := ""
	if !uninstall {
		var err error
		stagedKernel, err = os.Executable()
		if err != nil {
			return err
		}
	}
	return installDarwinScript(home, prefix, domain, stagedKernel, stagedTray, uninstall, ops)
}

type scriptFile struct {
	path   string
	data   []byte
	mode   os.FileMode
	exists bool
}

func readScriptFile(path string) (scriptFile, error) {
	f := scriptFile{path: path}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return f, err
	}
	if err := verifyScriptPath(info, false); err != nil {
		return f, err
	}
	f.exists, f.mode = true, info.Mode().Perm()
	f.data, err = io.ReadAll(io.LimitReader(file, 128<<20+1))
	if err == nil && len(f.data) > 128<<20 {
		err = errors.New("脚本安装文件超过大小限制")
	}
	return f, err
}

func verifyScriptPath(info os.FileInfo, dir bool) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || info.Mode().Perm()&0o022 != 0 || (dir && !info.IsDir()) || (!dir && (!info.Mode().IsRegular() || stat.Nlink != 1)) {
		return errors.New("脚本安装路径的文件类型、权限或归属不匹配，未接管")
	}
	return nil
}

// Inspect every component inside the current user's real home. Do not follow
// symlinks in the install prefix, LaunchAgents or the bin directory.
func verifyScriptDirs(home, dir string) error {
	rel, err := filepath.Rel(home, dir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return errors.New("脚本安装目录必须位于当前用户的主目录内")
	}
	for _, component := range append([]string{"."}, strings.Split(rel, string(os.PathSeparator))...) {
		home = filepath.Join(home, component)
		info, err := os.Lstat(home)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := verifyScriptPath(info, true); err != nil {
			return err
		}
	}
	return nil
}

func createScriptConfig(path, prefix string) error {
	if err := os.MkdirAll(prefix, 0o700); err != nil {
		return err
	}
	cfg := app.Default()
	cfg.DataDir, cfg.Log.File = prefix, ""
	cfg.Groups = []app.GroupConfig{}
	data, err := cfg.Marshal()
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Sync(), file.Close())
}

func verifyScriptConfigRuntime(path, prefix, home string, legacy bool) error {
	cfg, err := app.Load(path)
	if err != nil {
		return err
	}
	data := app.ExpandPath(cfg.DataDir)
	token := app.ExpandPath(cfg.Admin.TokenFile)
	if token == "" {
		token = filepath.Join(data, "admin.token")
	}
	for _, item := range []struct {
		path string
		dir  bool
	}{{data, true}, {token, false}, {app.ExpandPath(cfg.Log.File), false}} {
		if item.path == "" {
			continue
		}
		dir := item.path
		if !item.dir {
			dir = filepath.Dir(dir)
		}
		allowed := verifyScriptDirs(prefix, dir) == nil
		legacyData := filepath.Join(home, ".linkgate")
		if legacy && !allowed && (item.path == legacyData || item.path == filepath.Join(legacyData, "admin.token") || item.path == filepath.Join(legacyData, "kernel.log")) {
			allowed = verifyScriptDirs(home, dir) == nil
		}
		if !filepath.IsAbs(item.path) || !allowed {
			return errors.New("数据、令牌或日志路径不属于本脚本安装，未接管其他目录")
		}
		if !item.dir {
			info, err := os.Lstat(item.path)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err == nil {
				if err := verifyScriptPath(info, false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type scriptJob struct {
	label, binary    string
	plist, installed scriptFile
	loaded           bool
	live             launchd.Job
	generation       string
}

func verifyScriptJob(job scriptJob, targetProgram string, args []string, env map[string]string, config, home string) error {
	if (targetProgram != "" && targetProgram != job.binary) || (env["HOME"] != "" && env["HOME"] != home) ||
		(env["LINKGATE_CONFIG"] != "" && env["LINKGATE_CONFIG"] != config) || env["LINKGATE_TOKEN"] != "" || env["LINKGATE_ADMIN"] != "" ||
		(!slices.Equal(args, []string{job.binary, "-config", config}) && !(job.label == darwinScriptTrayLabel && slices.Equal(args, []string{job.binary}) && env["LINKGATE_CONFIG"] == config)) {
		return errors.New("LaunchAgent 属于其他安装或配置，未停止或覆盖现有服务")
	}
	return nil
}

func scriptProcessBirth(pid int) (string, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pid", pid)
	if err != nil || len(procs) != 1 {
		return "", errors.New("无法核验运行进程")
	}
	p := procs[0]
	born := p.Proc.P_starttime
	if int(p.Proc.P_pid) != pid || born.Sec <= 0 || p.Proc.P_stat == 5 || int(p.Eproc.Pcred.P_ruid) != os.Getuid() {
		return "", errors.New("进程用户或代次不匹配")
	}
	return fmt.Sprintf("%d:%d:%d", pid, born.Sec, born.Usec), nil
}

// lsof txt records include the executable alongside libraries. Verify the
// exact executable and check the kernel process birth before and after.
func inspectScriptProcess(command darwinCommand, birth func(int) (string, error), pid int, executable string) (string, error) {
	id := strconv.Itoa(pid)
	invalid := errors.New("无法确认运行进程的用户、代次或可执行路径")
	before, err := birth(pid)
	if err != nil {
		return "", err
	}
	out, err := command("/usr/sbin/lsof", "-nP", "-a", "-p", id, "-d", "txt", "-Fpn")
	if err != nil {
		return "", invalid
	}
	sawPID, sawPath := false, false
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "p") {
			if line != "p"+id {
				return "", invalid
			}
			sawPID = true
		}
		if sawPID && line == "n"+executable {
			sawPath = true
		}
	}
	after, err := birth(pid)
	if err != nil || before != after || !sawPath {
		return "", invalid
	}
	return before, nil
}

func readScriptLive(job scriptJob, config, home string, ops scriptInstallOps) (launchd.Job, bool, string, error) {
	live, loaded, err := ops.query(job.label)
	if err != nil || !loaded {
		return live, loaded, "", err
	}
	if live.Path != job.plist.path || live.Program != job.binary {
		return live, true, "", errors.New("运行中的 LaunchAgent 不属于此脚本安装")
	}
	if err := verifyScriptJob(job, live.Program, live.Arguments, live.Environment, config, home); err != nil {
		return live, true, "", err
	}
	if live.PID == 0 {
		return live, true, "", nil
	}
	if ops.process == nil {
		return live, true, "", errors.New("缺少进程归属核验")
	}
	generation, err := ops.process(live.PID, job.binary)
	if err == nil && generation == "" {
		err = errors.New("未知进程代次")
	}
	return live, true, generation, err
}

func inspectScriptJob(job *scriptJob, config, home string, ops scriptInstallOps) error {
	var err error
	job.live, job.loaded, job.generation, err = readScriptLive(*job, config, home, ops)
	if err != nil {
		return err
	}
	job.plist, err = readScriptFile(job.plist.path)
	if err != nil {
		return err
	}
	if job.loaded && !job.plist.exists {
		return errors.New("运行中的 LaunchAgent 缺少登记文件；无法回滚，未停止服务")
	}
	if !job.plist.exists {
		return nil
	}
	p, err := decodeDarwinAgent(job.plist.data)
	if err != nil || p.Label != job.label || p.BundleProgram != "" || p.RootDirectory != "" || p.UserName != "" {
		return errors.New("无法核验磁盘 LaunchAgent，未修改服务")
	}
	return verifyScriptJob(*job, p.Program, p.ProgramArguments, p.EnvironmentVariables, config, home)
}

func installDarwinScript(home, prefix, domain, stagedKernel, stagedTray string, uninstall bool, ops scriptInstallOps) error {
	if err := ops.checkGUI(); err != nil {
		return err
	}
	home, err := filepath.EvalSymlinks(home)
	if err != nil {
		return err
	}
	// The shell passes an absolute prefix. Accept the supplied home spelling
	// after normalization but reject aliases inside it.
	if !filepath.IsAbs(prefix) || filepath.Clean(prefix) == home {
		return errors.New("请指定主目录内的独立脚本安装目录")
	}
	prefix = filepath.Clean(prefix)
	agentDir, binDir := filepath.Join(home, "Library", "LaunchAgents"), filepath.Join(prefix, "bin")
	for _, dir := range []string{agentDir, binDir} {
		if err := verifyScriptDirs(home, dir); err != nil {
			return err
		}
	}
	lock, err := lockDarwinInstall(agentDir, darwinLaunchdLabel)
	if err != nil {
		return err
	}
	defer lock.Close()
	config := filepath.Join(prefix, "config.yaml")
	receiptPath := scriptChannelReceipt(config)
	receipt, err := readScriptFile(receiptPath)
	if err != nil {
		return err
	}
	if receipt.exists && (receipt.mode != 0600 || !bytes.Equal(receipt.data, scriptChannelContents(config))) {
		return errors.New("脚本安装渠道记录无效，未接管")
	}

	state, err := readScriptFile(filepath.Join(prefix, "."+darwinLaunchdLabel+".install-state"))
	if err != nil {
		return err
	}
	if state.exists && !slices.Contains([]string{"installed", "uninstalled"}, strings.TrimSpace(string(state.data))) {
		return errors.New("安装状态未知，未修改现有服务")
	}
	jobs := []scriptJob{
		{label: darwinLaunchdLabel, binary: filepath.Join(binDir, "linkgate")},
		{label: darwinScriptTrayLabel, binary: filepath.Join(binDir, "linkgate-tray")},
	}
	for i := range jobs {
		j := &jobs[i]
		j.plist.path = filepath.Join(agentDir, j.label+".plist")
		if err := inspectScriptJob(j, config, home, ops); err != nil {
			return err
		}
	}
	if uninstall && !jobs[0].plist.exists && !jobs[1].plist.exists {
		return nil
	}

	staged := []string{stagedKernel, stagedTray}
	var payload [2]scriptFile
	if !uninstall {
		for i := range jobs {
			j := &jobs[i]
			if staged[i] == "" {
				if j.plist.exists {
					return errors.New("已有托盘登记；必须先成功构建托盘，未修改安装")
				}
				continue
			}
			payload[i], err = readScriptFile(staged[i])
			if err != nil || !payload[i].exists || payload[i].mode&0o100 == 0 {
				return errors.New("安装暂存二进制不可用")
			}
			j.installed, err = readScriptFile(j.binary)
			if err != nil {
				return err
			}
			if j.installed.exists && !j.plist.exists && !(receipt.exists && state.exists && strings.TrimSpace(string(state.data)) == "uninstalled") {
				return errors.New("现有二进制没有可核验的脚本安装记录；请保留并移走它，或选择新的安装目录")
			}
			if j.loaded && !j.installed.exists {
				return errors.New("无法备份当前运行的二进制，未停止服务")
			}
		}
		configInfo, err := readScriptFile(config)
		if err != nil {
			return err
		}
		// An orphaned default config may belong to an App/Brew install whose
		// registration was detached. Only reuse configuration with script evidence.
		if configInfo.exists && !jobs[0].plist.exists && !receipt.exists {
			return errors.New("已有配置但没有可核验的脚本登记；请选择新的安装目录，未接管配置")
		}
		for _, name := range []string{"kernel.log", "tray.log"} {
			info, err := os.Lstat(filepath.Join(prefix, name))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err == nil {
				if err := verifyScriptPath(info, false); err != nil {
					return err
				}
			}
		}
		if !configInfo.exists {
			if state.exists || jobs[0].plist.exists {
				return errors.New("本脚本的配置已移除；请恢复配置或选择新的安装目录")
			}
			if !receipt.exists {
				if err := os.MkdirAll(prefix, 0700); err != nil {
					return err
				}
				if err := ops.write(receiptPath, scriptChannelContents(config), 0600); err != nil {
					return err
				}
				receipt.exists = true
			}
			if err := createScriptConfig(config, prefix); err != nil {
				return err
			}
		}

		if err := verifyScriptConfigRuntime(config, prefix, home, jobs[0].plist.exists || receipt.exists && state.exists && strings.TrimSpace(string(state.data)) == "uninstalled"); err != nil {
			return err
		}
		if _, err := ops.command(stagedKernel, "-config", config, "-check"); err != nil {
			return err
		}
		if err := os.MkdirAll(binDir, 0o700); err != nil {
			return err
		}
	}

	// Existing configs can acquire a receipt only after both legacy jobs have
	// been checked, or after this invocation created the new config exclusively.
	// Keep the receipt and config on rollback or explicit uninstall.
	if !receipt.exists {
		if uninstall && !jobs[0].plist.exists {
			return errors.New("没有可核验的脚本内核登记，未接管现有配置")
		}
		if err := ops.write(receiptPath, scriptChannelContents(config), 0600); err != nil {
			return err
		}
	}

	var undo []func() error
	var safe = [2]bool{true, true}
	var filesRestored = [2]bool{true, true}
	fail := func(cause error) error {
		var recovery []error
		for i := len(undo) - 1; i >= 0; i-- {
			if err := undo[i](); err != nil {
				recovery = append(recovery, err)
			}
		}
		if err := errors.Join(recovery...); err != nil {
			return errors.Join(cause, fmt.Errorf("回滚未完成，需手动恢复: %w", err))
		}
		return cause
	}
	remove := func(path string) error {
		if err := ops.remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	restore := func(f scriptFile) error {
		if f.exists {
			return ops.write(f.path, f.data, f.mode)
		}
		return remove(f.path)
	}
	put := func(index int, f scriptFile, data []byte, mode os.FileMode) error {
		if err := ops.write(f.path, data, mode); err != nil {
			return err
		}
		undo = append(undo, func() error {
			if index >= 0 && !safe[index] {
				return errors.New("此任务的运行状态或文件未核实，未覆盖其现场")
			}
			err := restore(f)
			if err != nil && index >= 0 {
				filesRestored[index] = false
			}
			return err
		})
		return nil
	}
	bootstrap := func(j scriptJob) error {
		_, err := ops.command("/bin/launchctl", "bootstrap", domain, j.plist.path)
		return err
	}
	bootout := func(j scriptJob) (bool, error) {
		_, err := ops.command("/bin/launchctl", "bootout", domain+"/"+j.label)
		if err == nil {
			return true, nil
		}
		// launchctl can time out after taking effect. Only a fresh, verified
		// absence permits compensation; any loaded or unknown job is left alone.
		_, loaded, _, checkErr := readScriptLive(j, config, home, ops)
		return checkErr == nil && !loaded, errors.Join(err, checkErr)
	}
	if uninstall {
		if err := put(-1, state, []byte("uninstalled\n"), 0o600); err != nil {
			return err
		}
	}
	for k := len(jobs) - 1; k >= 0; k-- {
		i, j := k, jobs[k]
		live, loaded, generation, err := readScriptLive(j, config, home, ops)
		if err != nil {
			return fail(err)
		}
		if loaded != j.loaded || (loaded && (live.PID != j.live.PID || generation != j.generation || !slices.Equal(live.Arguments, j.live.Arguments))) {
			return fail(errors.New("停服前 LaunchAgent 来源或进程代已变化"))
		}
		if !loaded {
			continue
		}
		detached, stopErr := bootout(j)
		if detached {
			undo = append(undo, func() error {
				if !safe[i] || !filesRestored[i] {
					return errors.New("原任务文件未能完整恢复，未重新启动")
				}
				_, loaded, _, err := readScriptLive(j, config, home, ops)
				if err != nil {
					return err
				}
				if loaded {
					return errors.New("回滚时任务已被加载，未接管")
				}
				disk, err := readScriptFile(j.plist.path)
				if err != nil {
					return err
				}
				if !disk.exists || disk.mode != j.plist.mode || !bytes.Equal(disk.data, j.plist.data) {
					return errors.New("回滚时原登记已变化，未重新加载")
				}
				if err := bootstrap(j); err != nil {
					return err
				}
				return waitScriptJob(j, config, home, ops)
			})
		}
		if stopErr != nil {
			return fail(stopErr)
		}
	}
	for k := range jobs {
		i := k
		if uninstall {
			i = len(jobs) - 1 - k
		}
		j := jobs[i]
		if uninstall {
			if j.plist.exists {
				if err := remove(j.plist.path); err != nil {
					return fail(err)
				}
				undo = append(undo, func() error {
					err := restore(j.plist)
					if err != nil {
						filesRestored[i] = false
					}
					return err
				})
			}
			continue
		}
		if !payload[i].exists {
			continue
		}
		if !j.installed.exists || !bytes.Equal(j.installed.data, payload[i].data) {
			if err := put(i, j.installed, payload[i].data, 0o700); err != nil {
				return fail(err)
			}
		}
		logPath := filepath.Join(prefix, []string{"kernel.log", "tray.log"}[i])
		plist := darwinAgentPlist(j.binary, config, home, j.label, logPath)
		if i == 1 {
			plist = bytes.Replace(plist, []byte("<key>KeepAlive</key><true/>"), []byte("<key>KeepAlive</key><false/>"), 1)
		}
		if err := put(i, j.plist, plist, 0o600); err != nil {
			return fail(err)
		}
		undo = append(undo, func() error {
			_, loaded, _, err := readScriptLive(j, config, home, ops)
			if err == nil && loaded {
				detached, stopErr := bootout(j)
				if !detached {
					err = stopErr
				}
			}
			if err != nil {
				safe[i] = false
			}
			return err
		})
		if err := bootstrap(j); err != nil {
			return fail(err)
		}
	}
	if !uninstall {
		// A successful bootstrap only accepts the plist. Observe each real PID and
		// its generation before claiming the installation; never probe user routes.
		for i, j := range jobs {
			if payload[i].exists {
				if err := waitScriptJob(j, config, home, ops); err != nil {
					return fail(err)
				}
			}
		}

		if err := put(-1, state, []byte("installed\n"), 0o600); err != nil {
			return fail(err)
		}
	}
	return nil
}

func waitScriptJob(j scriptJob, config, home string, ops scriptInstallOps) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, loaded, generation, err := readScriptLive(j, config, home, ops)
		if err == nil && loaded && generation != "" {
			return nil
		}
		if ctx.Err() != nil || ops.wait == nil || ops.wait(ctx) != nil {
			return errors.Join(errors.New("未确认任务已经启动"), err)
		}
	}
}
