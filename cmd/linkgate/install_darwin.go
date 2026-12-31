//go:build darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"text/scanner"
	"time"

	"linkgate/internal/app"
	"linkgate/internal/launchd"
)

// Package-level dependencies allow isolated tests without environment-controlled production labels.
var darwinLaunchdLabel = "dev.linkgate.kernel"
var darwinLaunchagentsDir string
var darwinInstallIfMissing = flag.Bool("install-if-missing", false, "仅首次初始化安装项（macOS App 内部引导）")

var darwinRestoreMissing = flag.Bool("restore-missing", false, "恢复缺失的本安装 LaunchAgent（配合 -install）")
var darwinPackageDetach = flag.Bool("package-detach", false, "移除本安装的 LaunchAgent，保留配置和卸载意图（配合 -uninstall）")
var darwinScriptPrefix = flag.String("script-prefix", "", "脚本安装或卸载目录（配合 -install 或 -uninstall）")
var darwinScriptTray = flag.String("script-tray", "", "脚本安装时已构建的托盘路径（内部参数）")

func init() {
	validateInstallModifiers = func(install, uninstall bool) error {
		if (*darwinRestoreMissing && *darwinInstallIfMissing) || ((*darwinRestoreMissing || *darwinInstallIfMissing) && !install) || (*darwinPackageDetach && !uninstall) {
			return fmt.Errorf("恢复/初始化参数须配合 -install；-package-detach 须配合 -uninstall")
		}
		if (*darwinScriptPrefix != "" && (!install && !uninstall || *darwinRestoreMissing || *darwinInstallIfMissing || *darwinPackageDetach)) || (*darwinScriptTray != "" && (*darwinScriptPrefix == "" || !install)) {
			return fmt.Errorf("脚本安装参数不能与 App 恢复或 Homebrew 分离参数混用")
		}
		return nil
	}
}

type darwinCommand func(string, ...string) ([]byte, error)

type darwinAgentIdentity struct {
	Program              string
	Label                string
	ProgramArguments     []string
	EnvironmentVariables map[string]string
	BundleProgram        string
	RootDirectory        string
	UserName             string
	PID                  int
}

type darwinInstallOps struct {
	initialOnly    bool
	restoreMissing bool
	packageDetach  bool
	command        darwinCommand
	read           func(string) ([]byte, error)
	write          func(string, []byte, os.FileMode) error
	remove         func(string) error
	query          func(string) (darwinAgentIdentity, bool, error)
}

func runInstall(configPath string, uninstall bool) error {
	if err := darwinInstallFlagError(); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if *darwinScriptPrefix != "" {
		return runDarwinScriptInstall(home, *darwinScriptPrefix, *darwinScriptTray, uninstall)
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	binary, err = darwinRealPath(binary)
	if err != nil {
		return err
	}
	if err := darwinStableBinary(binary, home); err != nil {
		return err
	}
	configPath, err = darwinRealPath(app.ExpandPath(configPath))
	if err != nil {
		return err
	}
	agentDir := darwinLaunchagentsDir
	if agentDir == "" {
		agentDir = filepath.Join(home, "Library", "LaunchAgents")
	}
	ops := darwinInstallOps{restoreMissing: *darwinRestoreMissing, packageDetach: *darwinPackageDetach, initialOnly: *darwinInstallIfMissing, command: runDarwinCommand, read: os.ReadFile, write: writeDarwinFile, remove: os.Remove}
	ops.query = func(label string) (darwinAgentIdentity, bool, error) { return queryDarwinAgent(label, ops.command) }
	return installDarwinAgent(configPath, binary, home, darwinLaunchdLabel, agentDir, uninstall, ops)
}

func darwinInstallFlagError() error {
	var unsupported string
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "dryrun", "install-start", "install-autostart", "install-tray", "install-open-panel":
			unsupported = f.Name
		}
	})
	if unsupported == "" && windowsInstall.dryrun {
		unsupported = "dryrun"
	}
	if unsupported == "" && !windowsInstall.start {
		unsupported = "install-start"
	}
	if unsupported != "" {
		return fmt.Errorf("macOS 不支持 -%s，未修改安装", unsupported)
	}
	return nil
}

func darwinRealPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		return real, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if target, linkErr := os.Readlink(path); linkErr == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		return darwinRealPath(target)
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", err
	}
	real, err = darwinRealPath(parent)
	return filepath.Join(real, filepath.Base(path)), err
}

func darwinStableBinary(binary, home string) error {
	if !strings.HasPrefix(binary, "/Volumes/") && !strings.Contains(binary, "/AppTranslocation/") {
		for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
			real, err := darwinRealPath(root)
			if err == nil && strings.HasPrefix(binary, real+string(os.PathSeparator)) {
				return nil
			}
		}
	}
	return fmt.Errorf("请先把 Linkgate.app 拖进 Applications，再从那里启动；拒绝注册临时或未安装位置")
}

func runDarwinCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return output, nil
}

func decodeDarwinAgent(data []byte) (darwinAgentIdentity, error) {
	cmd := exec.Command("/usr/bin/plutil", "-convert", "json", "-o", "-", "--", "-")
	cmd.Stdin = bytes.NewReader(data)
	output, err := cmd.Output()
	var identity darwinAgentIdentity
	if err == nil {
		err = json.Unmarshal(output, &identity)
	}
	return identity, err
}

// launchctl list emits its own dictionary syntax (semicolon-separated arrays), not a valid plist.
func decodeDarwinList(data []byte) (darwinAgentIdentity, error) {
	var identity darwinAgentIdentity
	invalid := fmt.Errorf("无法解析 launchctl list 输出，未修改服务")
	var lexer scanner.Scanner
	lexer.Init(bytes.NewReader(data))
	lexer.Mode = scanner.ScanStrings | scanner.ScanInts | scanner.ScanIdents
	bad := false
	lexer.Error = func(*scanner.Scanner, string) { bad = true }
	if lexer.Scan() != '{' {
		return identity, invalid
	}
	values := make(map[string]any)
	for token := lexer.Scan(); token != '}'; token = lexer.Scan() {
		if token != scanner.String {
			return identity, invalid
		}
		key, err := strconv.Unquote(lexer.TokenText())
		if err != nil || lexer.Scan() != '=' {
			return identity, invalid
		}
		if _, exists := values[key]; exists {
			return identity, invalid
		}
		token = lexer.Scan()
		var value any
		switch token {
		case scanner.String:
			value, err = strconv.Unquote(lexer.TokenText())
		case scanner.Int, '-':
			text := lexer.TokenText()
			if token == '-' {
				if lexer.Scan() != scanner.Int {
					return identity, invalid
				}
				text += lexer.TokenText()
			}
			value, err = strconv.Atoi(text)
		case scanner.Ident:
			text := lexer.TokenText()
			if text != "true" && text != "false" {
				return identity, invalid
			}
			value = text == "true"
		case '(':
			var args []string
			for item := lexer.Scan(); item != ')'; item = lexer.Scan() {
				if item != scanner.String {
					return identity, invalid
				}
				argument, err := strconv.Unquote(lexer.TokenText())
				if err != nil {
					return identity, invalid
				}
				args = append(args, argument)
				separator := lexer.Scan()
				if separator == ')' {
					break
				}
				if separator != ';' && separator != ',' {
					return identity, invalid
				}
			}
			value = args
		default:
			return identity, invalid
		}
		if err != nil || lexer.Scan() != ';' {
			return identity, invalid
		}
		values[key] = value
	}
	token := lexer.Scan()
	if token == ';' {
		token = lexer.Scan()
	}
	if token != scanner.EOF || bad {
		return identity, invalid
	}
	var ok bool
	identity.Label, ok = values["Label"].(string)
	if !ok {
		return identity, invalid
	}
	if v, exists := values["Program"]; exists {
		if identity.Program, ok = v.(string); !ok {
			return identity, invalid
		}
	}
	identity.ProgramArguments, ok = values["ProgramArguments"].([]string)
	if !ok {
		return identity, invalid
	}
	if value, exists := values["PID"]; exists {
		identity.PID, ok = value.(int)
		if !ok || identity.PID < 0 {
			return identity, invalid
		}
	}
	return identity, nil
}

func queryDarwinAgent(label string, command darwinCommand) (darwinAgentIdentity, bool, error) {
	if err := launchd.CheckGUI(launchd.Command(command)); err != nil {
		return darwinAgentIdentity{}, false, err
	}
	output, err := command("/bin/launchctl", "list", label)
	if darwinAgentAbsent(err) {
		return darwinAgentIdentity{}, false, nil
	}
	if err != nil {
		return darwinAgentIdentity{}, false, err
	}
	identity, err := decodeDarwinList(output)
	return identity, err == nil, err
}

func darwinAgentAbsent(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && (exit.ExitCode() == 3 || exit.ExitCode() == 113)
}

func verifyDarwinOwner(identity darwinAgentIdentity, binary, config, label string) error {
	conflict := fmt.Errorf("LaunchAgent 属于其他安装或配置，请先从原安装位置卸载；未修改现有服务")
	if identity.Label != label || len(identity.ProgramArguments) != 3 || identity.ProgramArguments[0] == "" || identity.ProgramArguments[1] != "-config" {
		return conflict
	}
	for _, path := range []string{identity.ProgramArguments[0], identity.Program} {
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			return conflict
		}
		real, err := darwinRealPath(path)
		if err != nil || real != binary {
			return conflict
		}
	}
	oldConfig, err := darwinRealPath(app.ExpandPath(identity.ProgramArguments[2]))
	if err != nil || oldConfig != config {
		return conflict
	}
	return nil
}

func writeDarwinFile(path string, data []byte, mode os.FileMode) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".linkgate-install-*")
	if err != nil {
		return err
	}
	if err = file.Chmod(mode); err == nil {
		_, err = file.Write(data)
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func lockDarwinInstall(agentDir, label string) (*os.File, error) {
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(agentDir, "."+label+".install-lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := lock.Stat()
	if err == nil {
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != os.Getuid() || stat.Nlink != 1 || !info.Mode().IsRegular() || info.Mode().Perm()&0o022 != 0 {
			err = fmt.Errorf("安装锁的文件类型、权限或归属不匹配")
		}
	}
	if err == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func installDarwinAgent(configPath, binary, home, label, agentDir string, uninstall bool, ops darwinInstallOps) error {
	lock, err := lockDarwinInstall(agentDir, label)
	if err != nil {
		return err
	}
	defer lock.Close()
	plistPath := filepath.Join(agentDir, label+".plist")
	statePath := filepath.Join(filepath.Dir(configPath), "."+label+".install-state")
	domain := "gui/" + strconv.Itoa(os.Getuid())
	live, loaded, err := ops.query(label)
	if err != nil {
		return err
	}
	oldPlist, err := ops.read(plistPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	plistExists := err == nil
	if plistExists {
		identity, err := decodeDarwinAgent(oldPlist)
		if err != nil {
			return fmt.Errorf("无法核验现有 LaunchAgent，未修改: %w", err)
		}
		if err := verifyDarwinOwner(identity, binary, configPath, label); err != nil {
			return err
		}
	}
	if loaded {
		if err := verifyDarwinOwner(live, binary, configPath, label); err != nil {
			return err
		}
		if !plistExists && !ops.restoreMissing && !ops.packageDetach {
			return fmt.Errorf("现有运行服务缺少 LaunchAgent 文件，请先从原安装位置修复；未停止服务")
		}
	}
	// Homebrew invokes the same uninstall directive on upgrade and removal.
	// Never fabricate user intent or touch ~/.linkgate in either case.
	if ops.packageDetach && !loaded && !plistExists {
		return nil
	}
	oldState, err := ops.read(statePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	stateExists := err == nil
	receipt, err := readScriptFile(scriptChannelReceipt(configPath))
	if err != nil {
		return err
	}
	transfer := false
	if receipt.exists {
		switch {
		case receipt.mode == 0600 && bytes.Equal(receipt.data, scriptChannelReleased(configPath)):
			// An explicit App install already accepted this handoff.
		case receipt.mode == 0600 && bytes.Equal(receipt.data, scriptChannelContents(configPath)):
			if uninstall || ops.initialOnly || ops.restoreMissing || strings.TrimSpace(string(oldState)) != "uninstalled" {
				return fmt.Errorf("此配置属于脚本渠道；请先显式卸载脚本，再从 App 明确安装")
			}
			if _, trayLoaded, err := ops.query(darwinScriptTrayLabel); err != nil || trayLoaded {
				return fmt.Errorf("脚本托盘仍运行或归属未知，未切换渠道")
			}
			if _, err := ops.read(filepath.Join(agentDir, darwinScriptTrayLabel+".plist")); !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("脚本托盘登记仍存在或无法核验，未切换渠道")
			}
			transfer = true
		default:
			return fmt.Errorf("脚本渠道收据无法核验，未修改服务")
		}
	}

	// Only unattended initialization and missing-registration repair honor the
	// uninstall veto. Bare -install is the user's new install intent; commit it
	// to the marker only after the normal ownership checks and bootstrap succeed.
	if ops.restoreMissing {
		if stateExists && strings.TrimSpace(string(oldState)) != "installed" {
			return fmt.Errorf("安装状态不允许恢复")
		}
		if plistExists {
			return fmt.Errorf("服务已注册，未重装")
		}
	}
	if ops.initialOnly && !uninstall {
		if strings.TrimSpace(string(oldState)) == "uninstalled" || (stateExists && !plistExists) {
			return fmt.Errorf("安装已被移除，不会自动重新安装，请明确运行 -install")
		}
		if plistExists {
			return nil
		}
	}
	remove := func(path string) error {
		if err := ops.remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	bootout := func() error {
		_, err := ops.command("/bin/launchctl", "bootout", domain+"/"+label)
		if darwinAgentAbsent(err) {
			return nil
		}
		return err
	}
	rollback := func(cause error, bootstrapAttempted bool) error {
		var recovery []error
		if bootstrapAttempted {
			recovery = append(recovery, bootout())
		}
		var plistRestoreErr error
		if plistExists {
			plistRestoreErr = ops.write(plistPath, oldPlist, 0o600)
			if plistRestoreErr != nil {
				// Atomic replacement can fail before changing the old file (for example, a read-only directory).
				if current, readErr := ops.read(plistPath); readErr == nil && bytes.Equal(current, oldPlist) {
					plistRestoreErr = nil
				}
			}
		} else {
			plistRestoreErr = remove(plistPath)
		}
		recovery = append(recovery, plistRestoreErr)
		if stateExists {
			recovery = append(recovery, ops.write(statePath, oldState, 0o600))
		} else {
			recovery = append(recovery, remove(statePath))
		}
		if loaded && plistRestoreErr == nil {
			_, err := ops.command("/bin/launchctl", "bootstrap", domain, plistPath)
			recovery = append(recovery, err)
		}
		if err := errors.Join(recovery...); err != nil {
			return errors.Join(cause, fmt.Errorf("回滚失败，需要手动恢复原安装: %w", err))
		}
		return fmt.Errorf("操作失败，已恢复原安装状态: %w", cause)
	}

	if uninstall && ops.packageDetach {
		if loaded {
			if err := bootout(); err != nil {
				return err
			}
		}
		if err := remove(plistPath); err != nil {
			if loaded && plistExists {
				_, restartErr := ops.command("/bin/launchctl", "bootstrap", domain, plistPath)
				return errors.Join(err, restartErr)
			}
			return err
		}
		return nil
	}
	if uninstall {
		if err := os.MkdirAll(filepath.Dir(statePath), 0o700); err != nil {
			return err
		}
		// Record explicit intent before stopping, so a still-running tray cannot reinstall it.
		if err := ops.write(statePath, []byte("uninstalled\n"), 0o600); err != nil {
			return err
		}
		if loaded {
			if err := bootout(); err != nil {
				if stateExists {
					return errors.Join(err, ops.write(statePath, oldState, 0o600))
				}
				return errors.Join(err, remove(statePath))
			}
		}
		if err := remove(plistPath); err != nil {
			return rollback(err, false)
		}
		return nil
	}

	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		if ops.restoreMissing {
			return fmt.Errorf("配置不存在，未恢复服务")
		}
		if ops.initialOnly {
			created, err := app.EnsureDefaultConfig(configPath)
			if err != nil {
				return err
			}
			if !created {
				return fmt.Errorf("配置已存在，请明确恢复后台服务")
			}
		} else if _, err := ops.command(binary, "-config", configPath, "-init"); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if ops.initialOnly {
		return fmt.Errorf("配置已存在，请明确恢复后台服务")
	}
	if _, err := ops.command(binary, "-config", configPath, "-check"); err != nil {
		return err
	}
	logPath := filepath.Join(filepath.Dir(configPath), "kernel.log")
	for _, dir := range []string{agentDir, filepath.Dir(logPath)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	if loaded && ops.restoreMissing {
		// The live job was verified under the lock. Restore its on-disk
		// registration for next login without interrupting it.
		return ops.write(plistPath, darwinAgentPlist(binary, configPath, home, label, logPath), 0o600)
	}
	if loaded {
		if err := bootout(); err != nil {
			return err
		}
	}
	if err := ops.write(plistPath, darwinAgentPlist(binary, configPath, home, label, logPath), 0o600); err != nil {
		return rollback(err, false)
	}
	if _, err := ops.command("/bin/launchctl", "bootstrap", domain, plistPath); err != nil {
		return rollback(err, false)
	}
	if err := ops.write(statePath, []byte("installed\n"), 0600); err != nil {
		return rollback(err, true)
	}
	if transfer {
		if err := ops.write(receipt.path, scriptChannelReleased(configPath), 0600); err != nil {
			return rollback(err, true)
		}
	}

	fmt.Println("Linkgate 内核 LaunchAgent 已启动")
	return nil
}

func darwinAgentPlist(binary, configPath, home, label, logPath string) []byte {
	escape := func(value string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(value))
		return b.String()
	}
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key>
  <array><string>%s</string><string>-config</string><string>%s</string></array>
  <key>EnvironmentVariables</key>
  <dict><key>HOME</key><string>%s</string><key>LINKGATE_CONFIG</key><string>%s</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ProcessType</key><string>Background</string>
  <key>StandardOutPath</key><string>%s</string>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, escape(label), escape(binary), escape(configPath), escape(home), escape(configPath), escape(logPath), escape(logPath)))
}
