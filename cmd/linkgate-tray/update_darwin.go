//go:build darwin

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"linkgate/internal/app"
	"linkgate/internal/launchd"

	"golang.org/x/sys/unix"
)

const (
	darwinManualHelperArg  = "-macos-update-helper"
	darwinManualRecoverArg = "-macos-recover-update"
	darwinUpdateMethod     = "macos-manual-launchagent"
)

var darwinUpdateID = regexp.MustCompile(`^[0-9a-f]{32}$`)

type darwinManualUpdate struct {
	home, config, dataDir, base, token, port, tokenPath string
	binDir, agentDir, kernelLabel, trayLabel            string
	command                                             func(context.Context, string, ...string) ([]byte, error)
}

func newDarwinManualUpdate(home, config, agentDir, kernelLabel, trayLabel string) (*darwinManualUpdate, error) {
	u, err := newDarwinUpdatePaths(home, config, agentDir, kernelLabel, trayLabel)
	if err != nil {
		return nil, err
	}
	if err := u.readUpdateSettings(); err != nil {
		return nil, err
	}
	if err := u.readCredential(); err != nil {
		return nil, err
	}
	return u, nil
}

func newDarwinUpdatePaths(home, config, agentDir, kernelLabel, trayLabel string) (*darwinManualUpdate, error) {
	config = filepath.Clean(app.ExpandPath(config))
	if !filepath.IsAbs(config) {
		return nil, fmt.Errorf("手工安装更新要求使用绝对配置路径")
	}
	u := &darwinManualUpdate{home: home, config: config, agentDir: agentDir, binDir: filepath.Join(home, ".linkgate", "bin"),
		kernelLabel: kernelLabel, trayLabel: trayLabel, command: darwinUpdateCommand}
	return u, nil
}

func (u *darwinManualUpdate) readUpdateSettings() error {
	if _, err := darwinUpdateRegular(u.config, false); err != nil {
		return err
	}
	cfg, err := app.Load(u.config)
	if err != nil || cfg.Admin.Disabled || !filepath.IsAbs(cfg.DataDir) {
		return fmt.Errorf("无法核验配置或管理接口已禁用")
	}
	host, port, err := net.SplitHostPort(cfg.Admin.Listen)
	if err != nil {
		return fmt.Errorf("无法核验管理端口")
	}
	switch host {
	case "", "localhost", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("更新要求管理接口可通过本机回环访问")
	}
	u.base, u.port, u.dataDir = "http://"+net.JoinHostPort(host, port), port, cfg.DataDir
	tokenPath := app.ExpandPath(cfg.Admin.TokenFile)
	if tokenPath == "" {
		tokenPath = filepath.Join(u.dataDir, "admin.token")
	}
	u.tokenPath = tokenPath
	return nil
}

func (u *darwinManualUpdate) readCredential() error {
	info, err := darwinUpdateRegular(u.tokenPath, false)
	if err != nil || info.Mode().Perm()&0o077 != 0 || info.Size() > 4096 {
		return fmt.Errorf("无法核验私有管理令牌文件")
	}
	f, err := darwinUpdateOpen(u.tokenPath)
	if err != nil {
		return fmt.Errorf("无法读取原管理令牌")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	u.token = strings.TrimSpace(string(data))
	if err != nil || len(data) > 4096 || u.token == "" {
		return fmt.Errorf("无法读取原管理令牌")
	}
	return nil
}

func (u *darwinManualUpdate) qualifySettings(s localSettings) error {
	endpoint, err := normalizeDarwinAdmin(s.adminAddr)
	if err != nil || "http://"+endpoint != u.base || s.dataDir != u.dataDir || s.tokenFile != u.tokenPath || s.token == "" {
		return fmt.Errorf("管理地址、令牌路径或数据目录尚未生效；未读取新凭据")
	}
	return nil
}

func productionDarwinManualUpdate(config string) (*darwinManualUpdate, error) {
	u, err := productionDarwinUpdatePaths(config)
	if err != nil {
		return nil, err
	}
	if err := u.readUpdateSettings(); err != nil {
		return nil, err
	}
	if err := u.readCredential(); err != nil {
		return nil, err
	}
	return u, nil
}

func productionDarwinUpdatePaths(config string) (*darwinManualUpdate, error) {
	account, err := user.Current()
	if err != nil {
		return nil, fmt.Errorf("无法核验 macOS 用户目录")
	}
	home, err := filepath.EvalSymlinks(account.HomeDir)
	if err != nil {
		return nil, err
	}
	if arm, _ := unix.SysctlUint32("hw.optional.arm64"); arm == 1 && runtime.GOARCH != "arm64" {
		return nil, fmt.Errorf("当前在 Rosetta 下运行；请从发布页安装原生 arm64 版本")
	}
	return newDarwinUpdatePaths(home, config, filepath.Join(home, "Library", "LaunchAgents"), darwinLaunchdLabel, "dev.linkgate.tray")
}

func (u *darwinManualUpdate) gui(ctx context.Context) error {
	return launchd.CheckGUI(func(name string, args ...string) ([]byte, error) { return u.command(ctx, name, args...) })
}

func (u *darwinManualUpdate) binary(name string) string { return filepath.Join(u.binDir, name) }
func (u *darwinManualUpdate) plist(label string) string {
	return filepath.Join(u.agentDir, label+".plist")
}
func (u *darwinManualUpdate) marker() string {
	return filepath.Join(filepath.Dir(u.config), "."+u.kernelLabel+".install-state")
}

// darwinManualUpdateForTray is the platform handoff: call before offering the
// local action, then repeat its checks when the user actually selects it.
func darwinManualUpdateForTray(ctx context.Context, settings localSettings, installMethod string) (*darwinManualUpdate, error) {
	u, state, err := darwinManualUpdateSource(ctx, settings, installMethod)
	if err != nil {
		return nil, err
	}
	if err := u.readUpdateSettings(); err != nil {
		return nil, err
	}
	return qualifyDarwinUpdateInstall(ctx, u, state, settings)
}

func darwinManualUpdateSource(ctx context.Context, settings localSettings, installMethod string) (*darwinManualUpdate, darwinUpdateRuntime, error) {
	var empty darwinUpdateRuntime
	if installMethod == "brew" {
		return nil, empty, fmt.Errorf("由 Homebrew 管理，请运行 brew upgrade --cask linkgate")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, empty, err
	}
	if installMethod == "dmg" || bundledKernel(exe) != "" {
		return nil, empty, fmt.Errorf("Linkgate.app 请从官方发布页下载更新")
	}
	u, err := productionDarwinUpdatePaths(settings.configPath)
	if err != nil {
		return nil, empty, err
	}
	if exe != u.binary("linkgate-tray") {
		return nil, empty, fmt.Errorf("不属于当前用户的手工二进制安装，请从官方发布页获取对应安装包")
	}
	if err := u.gui(ctx); err != nil {
		return nil, empty, err
	}
	state, err := u.inspect(ctx)
	if err != nil {
		return nil, empty, err
	}
	if state.tray.PID != os.Getpid() || state.kernel.PID <= 0 {
		return nil, empty, fmt.Errorf("当前托盘或内核不是本安装的运行任务")
	}
	return u, state, nil
}

func qualifyDarwinUpdateInstall(ctx context.Context, u *darwinManualUpdate, state darwinUpdateRuntime, settings localSettings) (*darwinManualUpdate, error) {
	if err := u.qualifySettings(settings); err != nil {
		return nil, err
	}
	// Only a matched active tuple may reopen its private credential file; the
	// worker's original transaction contract requires the same file and token.
	if err := u.checkListener(ctx, state.kernel); err != nil {
		return nil, err
	}
	if err := u.readCredential(); err != nil {
		return nil, err
	}
	if u.token != settings.token {
		return nil, fmt.Errorf("管理令牌文件已变化；暂不安装，仍可检查或下载更新")
	}
	if _, err := u.baseline(ctx, state); err != nil {
		return nil, err
	}
	return u, nil
}

func (u *darwinManualUpdate) helperPaths(id string) (string, string) {
	return filepath.Join(u.dataDir, "updates", "macos-helper-"+id), u.plist(u.kernelLabel + ".update-" + id)
}

func (u *darwinManualUpdate) launch(ctx context.Context, id, version string) error {
	return u.launchWithWorker(ctx, id, version, u.binary("linkgate-tray"), []string{darwinManualHelperArg, u.config, id})
}

func (u *darwinManualUpdate) launchWithWorker(ctx context.Context, id, version, executable string, args []string) error {
	if !darwinUpdateID.MatchString(id) {
		return fmt.Errorf("无效的更新事务")
	}
	if err := u.gui(ctx); err != nil {
		return err
	}
	tx, err := app.OpenUpdateTransaction(u.dataDir, nil)
	if err != nil {
		return err
	}
	defer tx.Close()
	j := tx.Journal()
	if j == nil || j.ID != id || j.Verified.Candidate.Version != version || j.Phase != app.UpdateVerified || !darwinUpdateCandidate(j.Verified.Candidate) {
		return fmt.Errorf("待安装更新已变化，请重新检查")
	}
	if _, err := tx.Verified(); err != nil {
		return err
	}
	helper, plist := u.helperPaths(id)
	if _, err := os.Lstat(plist); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("更新执行器已登记，请查看事务状态")
	}
	if err := darwinUpdateCopy(executable, helper, 0o700); err != nil {
		return err
	}
	logPath := helper + ".log"
	if err := darwinUpdateWrite(logPath, strings.NewReader(""), 0o600); err != nil {
		return err
	}
	label := u.kernelLabel + ".update-" + id
	x := func(s string) string { var b bytes.Buffer; _ = xml.EscapeText(&b, []byte(s)); return b.String() }
	var argv strings.Builder
	for _, arg := range append([]string{helper}, args...) {
		fmt.Fprintf(&argv, "<string>%s</string>", x(arg))
	}
	data := fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string><key>ProgramArguments</key><array>%s</array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
<key>LimitLoadToSessionType</key><string>Aqua</string><key>ProcessType</key><string>Background</string>
<key>StandardErrorPath</key><string>%s</string><key>StandardOutPath</key><string>%s</string>
</dict></plist>`, x(label), argv.String(), x(logPath), x(logPath))
	if err := darwinUpdateWrite(plist, bytes.NewReader(data), 0o600); err != nil {
		return err
	}
	if err := tx.Close(); err != nil {
		return err
	}
	if _, err := u.command(ctx, "/bin/launchctl", "bootstrap", u.domain(), plist); err != nil {
		// launchctl can report an error after registering the job; preserve the
		// launcher's recovery entry unless the domain confirms it was absent.
		if _, printErr := u.command(ctx, "/bin/launchctl", "print", u.domain()+"/"+label); darwinUpdateAbsent(printErr) {
			_ = darwinUpdateRemove(plist)
		}
		return fmt.Errorf("无法启动独立更新执行器: %w", err)
	}
	return nil
}

func darwinUpdateCandidate(c app.UpdateCandidate) bool {
	return c.Channel == app.UpdateMacOSManual && c.GOOS == "darwin" && c.GOARCH == runtime.GOARCH
}

// Handle only the exact private invocation before the tray enters AppKit. The
// launchd job has its own executable and is not a child of the stopped tray job.
func init() {
	if len(os.Args) == 1 || (os.Args[1] != darwinManualHelperArg && os.Args[1] != darwinManualRecoverArg) {
		return
	}
	helper := os.Args[1] == darwinManualHelperArg
	if (helper && len(os.Args) != 4) || (!helper && len(os.Args) != 3) {
		fmt.Fprintln(os.Stderr, "用法：linkgate-tray -macos-recover-update <绝对配置路径>")
		os.Exit(2)
	}
	u, err := productionDarwinManualUpdate(os.Args[2])
	if err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		if helper {
			id := os.Args[3]
			if !darwinUpdateID.MatchString(id) {
				err = fmt.Errorf("无效的更新事务")
			} else {
				exe, exeErr := os.Executable()
				expected, plist := u.helperPaths(id)
				if exeErr == nil && exe == expected {
					err = u.execute(ctx, id, false)
					// Successful exit (including handled failures) disables launchd
					// retry. An interrupted switch can still be recovered manually.
					if j, readErr := app.ReadUpdateJournal(u.dataDir); readErr == nil && j != nil && j.ID == id && !darwinUpdateInterrupted(j.Phase) {
						_ = darwinUpdateRemove(plist)
					}
				} else {
					err = fmt.Errorf("更新执行器路径不符")
				}
			}
		} else {
			err = u.execute(ctx, "", true)
		}
		cancel()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Linkgate 更新:", err)
		if !helper {
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func darwinUpdateInterrupted(phase app.UpdatePhase) bool {
	return phase == app.UpdateSnapshotReady || phase == app.UpdateSwitching || phase == app.UpdateVerifying || phase == app.UpdateRestoring
}

func darwinUpdateWait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func darwinUpdateTokenHash(token string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
}

func darwinUpdateDigest(path string) (string, int64, error) {
	f, err := darwinUpdateOpen(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func (u *darwinManualUpdate) domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }
