//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"linkgate/cmd/internal/winkernel"
	"linkgate/internal/app"
)

// 所有系统工具都隐藏窗口，路径通过环境传递，不拼进 PowerShell 源码。
func windowsCommand(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd
}

func decodeWindowsOutput(out []byte) string {
	if utf8.Valid(out) {
		return string(out)
	}
	kernel := syscall.NewLazyDLL("kernel32.dll")
	codepage, _, _ := kernel.NewProc("GetConsoleOutputCP").Call()
	if codepage == 0 || codepage == 65001 {
		codepage, _, _ = kernel.NewProc("GetOEMCP").Call()
	}
	return decodeWindowsCodepage(out, codepage)
}

func decodeWindowsCodepage(out []byte, codepage uintptr) string {
	if len(out) == 0 {
		return ""
	}
	convert := syscall.NewLazyDLL("kernel32.dll").NewProc("MultiByteToWideChar")
	count, _, _ := convert.Call(codepage, 0, uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), 0, 0)
	if count == 0 {
		return string(out)
	}
	text := make([]uint16, count)
	written, _, _ := convert.Call(codepage, 0, uintptr(unsafe.Pointer(&out[0])), uintptr(len(out)), uintptr(unsafe.Pointer(&text[0])), count)
	if written == 0 {
		return string(out)
	}
	return syscall.UTF16ToString(text)
}

func windowsPowerShell(script string, values map[string]string) ([]byte, error) {
	u := utf16.Encode([]rune("$ErrorActionPreference = 'Stop'; [Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false); " + script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	cmd := windowsCommand("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.Env = append(os.Environ(), "LINKGATE_INSTALL_SELF="+strconv.Itoa(os.Getpid()))
	for key, value := range values {
		cmd.Env = append(cmd.Env, "LINKGATE_INSTALL_"+key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("Windows 操作失败: %w\n%s", err, decodeWindowsOutput(out))
	}
	return out, nil
}

type windowsState struct {
	SID           string           `json:"SID"`
	SessionID     uint32           `json:"SessionID"`
	Task          *windowsTask     `json:"Task"`
	Processes     []windowsProcess `json:"Processes"`
	TrayProcesses []windowsProcess `json:"TrayProcesses"`
	TrayTarget    string           `json:"TrayTarget"`
	TrayArguments string           `json:"TrayArguments"`
}

func inspectWindowsInstall(values map[string]string) (windowsState, error) {
	out, err := windowsPowerShell(`
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding($false)
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$task = $null
try { $t = Get-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' -ErrorAction Stop } catch {
    if ($_.CategoryInfo.Category -ne 'ObjectNotFound') { throw }; $t = $null
}
if ($null -ne $t) {
    $owner = $t.Principal.UserId
    if ($owner -ne $sid) {
        try { $owner = (New-Object Security.Principal.NTAccount($owner)).Translate([Security.Principal.SecurityIdentifier]).Value } catch { throw '无法确认计划任务所有者，拒绝修改。' }
    }
    $logon = @($t.Triggers | Where-Object { $null -ne $_ -and $_.CimClass.CimClassName -eq 'MSFT_TaskLogonTrigger' }).Count -gt 0
    $task = @{ LogonTrigger = $logon; LogonType = [string]$t.Principal.LogonType; UserID = $owner; ActionCount = @($t.Actions).Count; Execute = $t.Actions[0].Execute; Arguments = $t.Actions[0].Arguments; WorkingDirectory = $t.Actions[0].WorkingDirectory }
}
function Read-LinkgateProcesses([string]$Name, [string]$Expected) {
    Get-CimInstance Win32_Process -Filter ("Name='" + $Name + "'") |
        Where-Object { $_.ProcessId -ne [int]$env:LINKGATE_INSTALL_SELF } | ForEach-Object {
            $process = $_
            $ownerSid, $commandLine = '', ''
            if ([string]$process.ExecutablePath -eq $Expected) {
                if ($Name -eq 'linkgate.exe') { $commandLine = [string]$process.CommandLine }
                try {
                    $owner = Invoke-CimMethod -InputObject $process -MethodName GetOwnerSid
                    if ($owner.ReturnValue -eq 0) { $ownerSid = [string]$owner.Sid }
                } catch { } # No result means ownership cannot be proven.
            }
            @{ PID = [int]$process.ProcessId; Path = [string]$process.ExecutablePath; CommandLine = $commandLine; OwnerSID = $ownerSid; SessionID = [uint32]$process.SessionId }
        }
}
$processes = @(Read-LinkgateProcesses 'linkgate.exe' $env:LINKGATE_INSTALL_EXE)
$trays = @(Read-LinkgateProcesses 'linkgate-tray.exe' $env:LINKGATE_INSTALL_TRAY)
$session = [System.Diagnostics.Process]::GetCurrentProcess().SessionId
$trayTarget, $trayArguments = '', ''
$shortcut = Join-Path ([Environment]::GetFolderPath('Startup')) 'Linkgate Tray.lnk'
if (Test-Path -LiteralPath $shortcut) {
    $item = Get-Item -LiteralPath $shortcut -Force
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw '登录启动项不是普通快捷方式，未做修改。' }
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcut)
    $trayTarget = [string]$link.TargetPath; $trayArguments = [string]$link.Arguments
    if (-not $trayTarget) { throw '无法核验登录启动项，未做修改。' }
}
# -NonInteractive 的 powershell.exe 会把管道输出序列化成 CLIXML；
# JSON 必须经 [Console]::WriteLine 直写 stdout 绕开序列化。
[Console]::WriteLine((@{ SID = $sid; SessionID = $session; Task = $task; Processes = $processes; TrayProcesses = $trays; TrayTarget = $trayTarget; TrayArguments = $trayArguments } | ConvertTo-Json -Depth 5 -Compress))
`, values)
	var state windowsState
	if err == nil {
		err = unmarshalWindowsState(out, &state)
	}
	if err == nil {
		for i := range state.Processes {
			p := &state.Processes[i]
			args, parseErr := parseWindowsCommandLine(p.CommandLine)
			if parseErr != nil {
				continue
			}
			config := app.ExpandPath(configFromWindowsArgs(args, ""))
			// The task's working directory cannot establish a live process's CWD.
			if filepath.IsAbs(config) {
				p.ConfigPath = filepath.Clean(config)
			}
		}
	}
	return state, err
}

// stripWindowsCLIXML 在 -NonInteractive 下 PowerShell 可能把输出包成 CLIXML
// （#< CLIXML 头 + <Objs> 包装 + progress 记录）。JSON 本体是第一个 '{' 起的
// 完整值，交给 json.Decoder 读取首个 JSON 值，忽略其后的 CLIXML 残余。
func stripWindowsCLIXML(out []byte) []byte {
	start := bytes.IndexByte(out, '{')
	if start < 0 {
		return out
	}
	return out[start:]
}

func unmarshalWindowsState(out []byte, state *windowsState) error {
	return json.NewDecoder(bytes.NewReader(stripWindowsCLIXML(out))).Decode(state)
}

func parseWindowsCommandLine(commandLine string) ([]string, error) {
	if commandLine == "" {
		return nil, fmt.Errorf("无法读取进程命令行")
	}
	text, err := syscall.UTF16PtrFromString(commandLine)
	if err != nil {
		return nil, err
	}
	var count int32
	argv, err := syscall.CommandLineToArgv(text, &count)
	if err != nil {
		return nil, err
	}
	defer syscall.LocalFree(syscall.Handle(uintptr(unsafe.Pointer(argv))))
	if count < 1 || count > 8192 {
		return nil, fmt.Errorf("进程参数数量异常")
	}
	args := make([]string, count)
	for i := range args {
		args[i] = syscall.UTF16ToString(argv[i][:])
	}
	return args, nil
}

func removeWindowsLegacyTask(state windowsState, values map[string]string) error {
	return cleanupWindowsLegacyTask(state.Task, state.SID, values["EXE"], func(task *windowsTask) error {
		values["TASK_ARGUMENTS"] = task.Arguments
		values["TASK_WORKING_DIRECTORY"] = task.WorkingDirectory
		_, err := windowsPowerShell(`
$t = $null
try { $t = Get-ScheduledTask -TaskName 'Linkgate' -TaskPath '\' -ErrorAction Stop } catch {
    if ($_.CategoryInfo.Category -ne 'ObjectNotFound') { throw }
}
if ($null -eq $t) { return }
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$owner = $t.Principal.UserId
if ($owner -ne $sid) { $owner = (New-Object Security.Principal.NTAccount($owner)).Translate([Security.Principal.SecurityIdentifier]).Value }
if ($sid -ne $env:LINKGATE_INSTALL_SID -or $owner -ne $sid -or @($t.Actions).Count -ne 1 -or
    ([string]$t.Actions[0].Execute).Replace('/', '\') -ne $env:LINKGATE_INSTALL_EXE.Replace('/', '\') -or
    [string]$t.Actions[0].Arguments -cne [string]$env:LINKGATE_INSTALL_TASK_ARGUMENTS -or
    [string]$t.Actions[0].WorkingDirectory -cne [string]$env:LINKGATE_INSTALL_TASK_WORKING_DIRECTORY) {
    throw '计划任务的所有者、程序、参数或工作目录已变化，拒绝修改。'
}
# Disable the trigger first, then stop only if there are live instances.
$scheduler = New-Object -ComObject 'Schedule.Service'
$scheduler.Connect()
$registered = $scheduler.GetFolder('\').GetTask('Linkgate')
if ($t.State -ne 'Disabled') { Disable-ScheduledTask -InputObject $t | Out-Null }
if ($registered.GetInstances(0).Count -gt 0) {
    Stop-ScheduledTask -InputObject $t
    $deadline = [DateTime]::UtcNow.AddSeconds(10)
    while ($registered.GetInstances(0).Count -gt 0) {
        if ([DateTime]::UtcNow -ge $deadline) { throw '旧计划任务未停止，未注销。' }
        Start-Sleep -Milliseconds 100
    }
}
Unregister-ScheduledTask -InputObject $t -Confirm:$false
`, values)
		if err != nil {
			return fmt.Errorf("停止或注销旧 Linkgate 计划任务失败；未写入新启动项: %w", err)
		}
		return nil
	})
}

func windowsLegacyTaskConfig(task *windowsTask) (string, error) {
	args, err := parseWindowsCommandLine(`"linkgate.exe" ` + task.Arguments)
	if err != nil {
		return "", err
	}
	config := app.ExpandPath(configFromWindowsArgs(args, ""))
	if config != "" && !filepath.IsAbs(config) && filepath.IsAbs(task.WorkingDirectory) && filepath.VolumeName(config) == "" && !strings.HasPrefix(config, `\`) && !strings.HasPrefix(config, "/") {
		config = filepath.Join(task.WorkingDirectory, config)
	}
	if !filepath.IsAbs(config) {
		return "", fmt.Errorf("旧 Linkgate 计划任务的配置路径无法核验；未做修改")
	}
	return filepath.Clean(config), nil
}

func verifyWindowsLegacyTaskConfig(task *windowsTask, configPath string) error {
	if task == nil {
		return nil
	}
	resolved, err := windowsLegacyTaskConfig(task)
	if err != nil {
		return err
	}
	if !sameWindowsPath(resolved, configPath) {
		return fmt.Errorf("旧 Linkgate 计划任务使用其他配置，请使用原配置；未做修改")
	}
	return nil
}

func windowsUninstallConfig(dir, requested string, task *windowsTask, explicit bool) (string, error) {
	if explicit {
		return requested, nil
	}
	old, err := readWindowsInstallMetadata(dir)
	if err != nil {
		return "", fmt.Errorf("无法核验安装的配置路径；请显式指定 -config 后重试: %w", err)
	}
	if old != nil {
		config := app.ExpandPath(old.Config)
		if !filepath.IsAbs(config) {
			return "", fmt.Errorf("安装状态缺少可核验的绝对配置路径；请显式指定 -config 后重试")
		}
		return filepath.Clean(config), nil
	}
	if task != nil {
		return windowsLegacyTaskConfig(task)
	}
	return requested, nil
}

// winkernel.Command and the wizard's tray/shortcut all run from the final
// install directory; a preflight candidate's temporary CWD is irrelevant.
func installerDataPath(cwd, path string) (string, error) {
	path = app.ExpandPath(path)
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	if filepath.VolumeName(path) != "" || strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("无法从程序工作目录核验盘符相对或根相对数据路径")
	}
	return filepath.Join(cwd, path), nil
}

// Follow existing prefixes too: a junction or DOS alias outside the spelling
// of {app} must not put user data into the archive/delete set.
func installerPhysicalDataPath(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
			return "", fmt.Errorf("数据路径的重解析目标不可核验")
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", err
		}
		tail = append(tail, filepath.Base(path))
		path = parent
	}
}

func checkInstallerData(dir, config string, cfg *app.Config, uninstall bool) error {
	return validateInstallerDataPaths(dir, config, cfg, uninstall, installerPhysicalDataPath)
}

func validateInstallerDataPaths(dir, config string, cfg *app.Config, uninstall bool, physical func(string) (string, error)) error {
	data := cfg.DataDir
	if data == "" {
		data = filepath.Dir(app.DefaultPath())
	}
	token := cfg.Admin.TokenFile
	if token == "" {
		token = filepath.Join(data, "admin.token")
	}
	buffer := cfg.Buffer.TempDir
	if buffer == "" {
		buffer = os.TempDir()
	}
	paths := []struct{ name, path string }{
		{"配置文件", config}, {"配置备份", config + ".bak"}, {"数据目录", data},
		{"管理令牌", token}, {"内核日志", cfg.Log.File}, {"请求暂存", buffer},
	}
	for _, entry := range paths {
		if entry.path == "" {
			continue
		}
		path, err := installerDataPath(dir, entry.path)
		if err != nil {
			return err
		}
		resolved, err := physical(path)
		if err != nil {
			return fmt.Errorf("%s的实际位置无法核验，未继续操作：%w", entry.name, err)
		}
		for _, candidate := range []string{path, resolved} {
			if !uninstall && rootsOverlap(dir, candidate) {
				return fmt.Errorf("%s与程序目录重叠；请把程序装在独立目录，安装器不会移动数据", entry.name)
			}
			if uninstall && (sameWindowsPath(dir, candidate) && entry.name != "数据目录" && entry.name != "请求暂存" || installerOwnedPath(dir, candidate)) {
				return fmt.Errorf("%s与安装器将处理的文件重叠；请先保全数据，不会移动或删除它", entry.name)
			}
		}
	}
	return nil
}

func installerOwnedPath(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, `..\`) {
		return false
	}
	first, _, _ := strings.Cut(strings.ToLower(rel), `\`)
	_, known := customInstallerEntries[first]
	return known || looksLikeUninstallerFile(first) || first == installerArchiveName
}

func validateWindowsInstallConfig(configPath, customDir string, running, preflight bool, keepConfig bool) (*app.Config, error) {
	cfg, err := app.Load(configPath)
	if errors.Is(err, os.ErrNotExist) {
		if customDir != "" {
			if err := checkInstallerData(customDir, configPath, app.Default(), false); err != nil {
				return nil, err
			}
		}
		if keepConfig {
			return nil, fmt.Errorf("已登记的配置缺失，不会重新生成或移动配置")
		}
		if preflight {
			if !running {
				// A fresh install still has to reject a claimed default port
				// before reserving the root, not after copying its files.
				return nil, checkWindowsPorts(app.Default())
			}
			return nil, nil
		}
		if err := writeExample(configPath); err != nil {
			return nil, fmt.Errorf("初始化配置失败: %w", err)
		}
		cfg, err = app.Load(configPath)
	}
	if err != nil {
		return nil, fmt.Errorf("配置校验失败，请修正配置后重试: %w", err)
	}
	if customDir != "" {
		if err := checkInstallerData(customDir, configPath, cfg, false); err != nil {
			return nil, err
		}
	}
	if cfg.Admin.Disabled && windowsInstall.autostart {
		return nil, fmt.Errorf("配置已禁用管理接口，托盘无法判断内核是否运行。请启用管理接口或取消登录自启后重试；未修改启动项或计划任务")
	}
	if running {
		if !preflight {
			if err := probeWindowsKernel(context.Background(), cfg, configPath, ""); err != nil {
				return nil, fmt.Errorf("同目录内核尚未健康或实际配置不匹配，请先停止旧实例后重试；未修改启动项: %w", err)
			}
		}
	} else if err := checkWindowsPorts(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Recheck the live process before any Stop-Process; a path match alone does not establish ownership.
const windowsAssertProcessOwner = `
function Assert-LinkgateProcessOwner($Process, [bool]$AllowTaskSession) {
    $owner = Invoke-CimMethod -InputObject $Process -MethodName GetOwnerSid
    $session = [System.Diagnostics.Process]::GetCurrentProcess().SessionId
    if ($owner.ReturnValue -ne 0 -or $owner.Sid -ne $env:LINKGATE_INSTALL_SID -or
        ($Process.SessionId -ne $session -and -not ($AllowTaskSession -and $Process.SessionId -eq 0))) {
        throw '同目录 Linkgate 进程属于其他用户或会话，或无法核验归属；拒绝停止。'
    }
}
`

const windowsAssertCustomShortcut = `
function Assert-CustomShortcut($Path, $Shell) {
    if ($env:LINKGATE_INSTALL_STRICT_SHORTCUT -ne 'true') { return }
    $item = Get-Item -LiteralPath $Path -Force
    if ($item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint)) { throw '登录启动项类型已变化，拒绝修改。' }
    $link = $Shell.CreateShortcut($Path)
    if ($link.TargetPath -ne $env:LINKGATE_INSTALL_TRAY -or
        $link.Arguments -cne ('-config "' + $env:LINKGATE_INSTALL_CONFIG + '"')) {
        throw '登录启动项目标或配置已变化，拒绝修改。'
    }
}
`

// The outer Inno hook treats this as a successful cleanup with retained
// remnants, unlike an error from uninstallWindows itself.
type installerArchiveRetainedError struct{ err error }

func (e *installerArchiveRetainedError) Error() string {
	return "启动项已清理，未能归档全部安装器残留：" + e.err.Error()
}

func runInstall(configPath string, uninstall bool) error {
	var executable string
	var err error
	if windowsInstall.preflight {
		executable = filepath.Join(windowsInstall.targetDir, "linkgate.exe")
	} else {
		executable, err = os.Executable()
		if err != nil {
			return err
		}
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return err
	}
	directory := filepath.Dir(executable)
	if *rootPhase != "" {
		// Pass the original path, not filepath.Abs's normalized form.
		ticket, err := installerRootPhase(windowsInstall.targetDir, *rootPhase, *rootTicket, *rootCustom)
		if err == nil {
			fmt.Println(ticket)
		}
		return err
	}
	configPath, err = filepath.Abs(app.ExpandPath(configPath))
	if err != nil {
		return err
	}
	if !uninstall {
		if err := validateWindowsStartup(windowsInstall.autostart, windowsInstall.tray); err != nil {
			return err
		}
	}
	if windowsInstall.dryrun {
		if uninstall {
			fmt.Println("只读计划：核对任务所有者、程序与配置 → 停任务 → 注销任务 → 删除本安装的托盘启动项 → 停同目录内核/托盘；保留配置与日志")
		} else {
			fmt.Println("只读计划：核对旧实例、任务与配置 → 缺配置则初始化 → 校验配置和端口 → 停用、停止并注销本安装的旧任务 → 按选项创建托盘启动项及立即启动；不注册计划任务")
		}
		return nil
	}
	custom, err := guardDirectWindowsInstall(directory, windowsInstall.preflight, uninstall)
	if err != nil {
		return err
	}
	values := map[string]string{"EXE": executable, "DIR": directory, "TRAY": filepath.Join(directory, "linkgate-tray.exe")}
	state, err := inspectWindowsInstall(values)
	if err != nil {
		return fmt.Errorf("无法检查已有 Linkgate 安装: %w", err)
	}
	if err := verifyWindowsTask(state.Task, state.SID, executable); err != nil {
		return err
	}
	if !uninstall {
		if err := verifyWindowsStartupMigration(directory, state.Task, state.TrayTarget, windowsFlagExplicit(flag.CommandLine, "install-tray", "install-autostart")); err != nil {
			return err
		}
	}
	// S4U legacy tasks run in session 0; a verified task and matching owner/config are required.
	allowTaskSession := state.Task != nil && strings.EqualFold(state.Task.LogonType, "S4U")
	if err := verifyWindowsProcessOwners(state.Processes, executable, state.SID, state.SessionID, allowTaskSession); err != nil {
		return err
	}
	if err := verifyWindowsProcessOwners(state.TrayProcesses, values["TRAY"], state.SID, state.SessionID, false); err != nil {
		return err
	}
	if !uninstall {
		for _, p := range state.TrayProcesses {
			if !sameWindowsPath(p.Path, values["TRAY"]) {
				return fmt.Errorf("检测到其他目录或无法核验路径的 Linkgate 托盘，未修改启动项")
			}
		}
	}
	processes := state.Processes
	if uninstall {
		processes = nil
		for _, process := range state.Processes {
			if sameWindowsPath(process.Path, executable) {
				processes = append(processes, process)
			}
		}
		if custom || state.Task != nil || len(processes) > 0 {
			configPath, err = windowsUninstallConfig(directory, configPath, state.Task, windowsFlagExplicit(flag.CommandLine, "config"))
			if err != nil {
				return err
			}
		}
	}
	keepConfig := false
	customDir := ""
	if custom {
		customDir = directory
		if state.Task != nil {
			return fmt.Errorf("非默认向导安装不使用计划任务；发现外来任务，未做修改")
		}
		if state.TrayTarget != "" && (!sameWindowsPath(state.TrayTarget, values["TRAY"]) || state.TrayArguments != `-config "`+configPath+`"`) {
			return fmt.Errorf("登录启动项的程序或配置归属不符，未做修改")
		}
		if old, readErr := readWindowsInstallMetadata(directory); readErr != nil {
			return readErr
		} else if old != nil {
			keepConfig = true
			if !sameWindowsPath(old.Config, configPath) {
				return fmt.Errorf("已登记配置不匹配，不会更改路径")
			}
		}
	}
	if err := verifyWindowsLegacyTaskConfig(state.Task, configPath); err != nil {
		return err
	}
	running, err := classifyWindowsProcesses(processes, os.Getpid(), executable, configPath)
	if err != nil {
		return err
	}
	values["CONFIG"], values["SID"] = configPath, state.SID
	values["STRICT_SHORTCUT"] = strconv.FormatBool(custom)
	values["ALLOW_TASK_SESSION"] = strconv.FormatBool(allowTaskSession)
	if uninstall {
		var archive *uninstallArchive
		var archiveErr error
		if custom && *archiveUninstall {
			// Safety of the files Inno will delete is independent of whether
			// optional installer remnants can be archived.
			cfg, loadErr := app.Load(configPath)
			if loadErr != nil {
				return fmt.Errorf("不能核验卸载是否与数据重叠：%w", loadErr)
			}
			if err := checkInstallerData(directory, configPath, cfg, true); err != nil {
				return err
			}
			archive, archiveErr = planUninstallArchive(directory, configPath)
			if archive != nil {
				defer archive.close()
			}
		}
		values["KERNEL_PID"], values["KERNEL_COMMAND_LINE"] = "", ""
		if running {
			values["KERNEL_PID"] = strconv.Itoa(processes[0].PID)
			values["KERNEL_COMMAND_LINE"] = processes[0].CommandLine
		}
		if err := uninstallWindows(state, values); err != nil {
			return err
		}
		if archive != nil {
			archiveErr = archive.move()
		}
		if archiveErr != nil {
			// Foreign or unprovable remnants are never adopted. Inno can still
			// remove its recorded files, and a later install won't take them over.
			return &installerArchiveRetainedError{err: archiveErr}
		}
		return nil
	}
	if state.TrayTarget != "" && !sameWindowsPath(state.TrayTarget, values["TRAY"]) {
		return fmt.Errorf("Linkgate 托盘启动项属于其他安装目录，请先从原安装目录卸载；未做修改")
	}
	if windowsInstall.tray && !windowsInstall.preflight {
		if _, err := os.Stat(values["TRAY"]); err != nil {
			return fmt.Errorf("找不到托盘程序，请使用完整 Windows 安装包: %w", err)
		}
	}
	cfg, err := validateWindowsInstallConfig(configPath, customDir, running, windowsInstall.preflight, keepConfig)
	if err != nil || windowsInstall.preflight {
		return err
	}
	if err := removeWindowsLegacyTask(state, values); err != nil {
		return err
	}
	values["REGISTRATION_METHOD"] = windowsTrayRegistration
	values["WITH_TRAY"] = strconv.FormatBool(windowsInstall.tray)
	values["AUTOSTART"] = strconv.FormatBool(windowsInstall.autostart)
	_, err = windowsPowerShell(windowsAssertCustomShortcut+`
$startup = [Environment]::GetFolderPath('Startup')
$shortcut = Join-Path $startup 'Linkgate Tray.lnk'
$ws = New-Object -ComObject WScript.Shell
if (Test-Path -LiteralPath $shortcut) {
    Assert-CustomShortcut $shortcut $ws
    $current = $ws.CreateShortcut($shortcut).TargetPath
    if ($current.Replace('/', '\') -ne $env:LINKGATE_INSTALL_TRAY.Replace('/', '\')) { throw '托盘启动项属于其他安装，拒绝覆盖。' }
}
if ($env:LINKGATE_INSTALL_WITH_TRAY -eq 'true' -and $env:LINKGATE_INSTALL_AUTOSTART -eq 'true') {
    $sc = $ws.CreateShortcut($shortcut)
    $sc.TargetPath = $env:LINKGATE_INSTALL_TRAY
    $sc.Arguments = '-config "' + $env:LINKGATE_INSTALL_CONFIG + '"'
    $sc.WorkingDirectory = $env:LINKGATE_INSTALL_DIR
    $sc.IconLocation = $env:LINKGATE_INSTALL_TRAY + ',0'
    $sc.Save()
} elseif (Test-Path -LiteralPath $shortcut) {
    Remove-Item -LiteralPath $shortcut
}
@{ Config = $env:LINKGATE_INSTALL_CONFIG; Autostart = ($env:LINKGATE_INSTALL_AUTOSTART -eq 'true'); Tray = ($env:LINKGATE_INSTALL_WITH_TRAY -eq 'true'); RegistrationMethod = $env:LINKGATE_INSTALL_REGISTRATION_METHOD } | ConvertTo-Json | Set-Content -LiteralPath (Join-Path $env:LINKGATE_INSTALL_DIR 'install-state.json') -Encoding UTF8
`, values)
	if err != nil {
		return fmt.Errorf("未能配置托盘启动项或写入安装状态；请重试: %w", err)
	}
	if windowsInstall.start && windowsInstall.tray {
		// A tray can stay alive without onReady in a headless session. Start and
		// check the kernel independently, before inviting the tray to connect.
		if err := ensureWindowsInstalledKernel(cfg, configPath, values); err != nil {
			return err
		}
		values["MIGRATED_TASK"] = strconv.FormatBool(state.Task != nil)
		_, err = windowsPowerShell(windowsAssertProcessOwner+`
$trays = @(Get-Process -Name 'linkgate-tray' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $env:LINKGATE_INSTALL_TRAY })
# Direct -install migration may still have the old tray open. Restart only a same-path tray.
if ($env:LINKGATE_INSTALL_MIGRATED_TASK -eq 'true') {
    foreach ($tray in $trays) {
        $live = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $tray.Id)
        if ($null -eq $live) { continue }
        if ($live.ExecutablePath -ne $env:LINKGATE_INSTALL_TRAY) { throw '原托盘身份已变化，拒绝停止。' }
        Assert-LinkgateProcessOwner $live $false
        Stop-Process -InputObject $tray -Force
        if (-not $tray.WaitForExit(10000)) { throw '原托盘未退出，请先手动退出托盘再重试。' }
    }
    $trays = @()
}
if ($trays.Count -eq 0) {
    Start-Process -FilePath $env:LINKGATE_INSTALL_TRAY -ArgumentList ('-config "' + $env:LINKGATE_INSTALL_CONFIG + '"') -WorkingDirectory $env:LINKGATE_INSTALL_DIR
}
Start-Sleep -Milliseconds 250
if (@(Get-Process -Name 'linkgate-tray' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $env:LINKGATE_INSTALL_TRAY }).Count -eq 0) { throw '托盘启动后退出，请检查安装文件。' }
`, values)
		if err != nil {
			return fmt.Errorf("托盘启动失败；内核可能仍在运行: %w", err)
		}
		if windowsInstall.openPanel && !cfg.Admin.Disabled {
			values["PANEL"] = windowsAdminURL(cfg) + "/__linkgate/ui"
			if _, err := windowsPowerShell("Start-Process $env:LINKGATE_INSTALL_PANEL", values); err != nil {
				return fmt.Errorf("内核已运行，但自动打开面板失败: %w", err)
			}
		}
	}
	fmt.Println("Linkgate 安装完成。配置与内核日志保留在用户的 .linkgate 目录。")
	if windowsInstall.start && windowsInstall.tray {
		fmt.Println("已请求无窗口启动内核。")
	}
	if windowsInstall.autostart {
		fmt.Println("下次登录时由托盘无窗口启动内核；不会在运行期自动重启。")
	}
	return nil
}

func ensureWindowsInstalledKernel(cfg *app.Config, configPath string, values map[string]string) error {
	// A previously running instance might have been stopped by legacy task cleanup.
	state, err := inspectWindowsInstall(values)
	if err != nil {
		return fmt.Errorf("无法核验内核启动前的运行状态: %w", err)
	}
	if state.Task != nil {
		return fmt.Errorf("发现 Linkgate 计划任务仍存在，未启动第二个内核")
	}
	executable := values["EXE"]
	if err := verifyWindowsProcessOwners(state.Processes, executable, state.SID, state.SessionID, false); err != nil {
		return err
	}
	running, err := classifyWindowsProcesses(state.Processes, os.Getpid(), executable, configPath)
	if err != nil {
		return err
	}
	var done <-chan error
	var child *os.Process
	var kernelDir string
	if !running {
		if err := checkWindowsPorts(cfg); err != nil {
			return fmt.Errorf("未启动新内核: %w", err)
		}
		cmd := winkernel.Command(executable, configPath)
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("无法无窗口启动内核: %w", err)
		}
		child, kernelDir = cmd.Process, cmd.Dir
		if err := winkernel.Remember(executable, configPath, uint32(child.Pid)); err != nil {
			fmt.Fprintln(os.Stderr, "无法保存内核进程身份，托盘将不能通过菜单停止此内核。")
		}
		exited := make(chan error, 1)
		go func() {
			defer close(exited)
			exited <- cmd.Wait()
		}()
		done = exited
	}
	if cfg.Admin.Disabled {
		return nil
	}
	err = waitWindowsKernel(cfg, configPath, kernelDir, done)
	if err != nil && child != nil {
		return stopFailedWindowsInstallChild(child, done, err)
	}
	return err
}

func uninstallWindows(state windowsState, values map[string]string) error {
	if err := removeWindowsLegacyTask(state, values); err != nil {
		return err
	}
	_, err := windowsPowerShell(windowsAssertProcessOwner+windowsAssertCustomShortcut+`
$allowTaskSession = $env:LINKGATE_INSTALL_ALLOW_TASK_SESSION -eq 'true'
$kernels = @(Get-CimInstance Win32_Process -Filter "Name='linkgate.exe'" | Where-Object {
    $_.ProcessId -ne [int]$env:LINKGATE_INSTALL_SELF -and $_.ExecutablePath -eq $env:LINKGATE_INSTALL_EXE
})
foreach ($kernel in $kernels) {
    if ([string]$kernel.ProcessId -cne $env:LINKGATE_INSTALL_KERNEL_PID -or
        [string]$kernel.CommandLine -cne $env:LINKGATE_INSTALL_KERNEL_COMMAND_LINE) {
        throw '同目录内核进程或使用的配置已变化，拒绝停止。'
    }
    Assert-LinkgateProcessOwner $kernel $allowTaskSession
}
$shortcut = Join-Path ([Environment]::GetFolderPath('Startup')) 'Linkgate Tray.lnk'
if (Test-Path -LiteralPath $shortcut) {
    $ws = New-Object -ComObject WScript.Shell
    Assert-CustomShortcut $shortcut $ws
    if ($ws.CreateShortcut($shortcut).TargetPath -eq $env:LINKGATE_INSTALL_TRAY) { Remove-Item -LiteralPath $shortcut }
}
$trays = @(Get-Process -Name 'linkgate-tray' -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $env:LINKGATE_INSTALL_TRAY })
foreach ($p in $trays) {
    $live = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $p.Id)
    if ($null -eq $live) { continue }
    if ($live.ExecutablePath -ne $env:LINKGATE_INSTALL_TRAY) { throw '同目录托盘身份已变化，拒绝停止。' }
    Assert-LinkgateProcessOwner $live $false
    Stop-Process -InputObject $p -Force
    if (-not $p.WaitForExit(10000)) { throw '同目录托盘未退出，停止卸载。' }
}
foreach ($kernel in $kernels) {
    $p = Get-Process -Id $kernel.ProcessId -ErrorAction SilentlyContinue
    if ($null -eq $p) { continue }
    $current = Get-CimInstance Win32_Process -Filter ('ProcessId=' + $kernel.ProcessId)
    if ($null -eq $current) { continue }
    if ($p.Path -ne $env:LINKGATE_INSTALL_EXE -or $current.CreationDate -ne $kernel.CreationDate -or
        $current.CommandLine -cne $env:LINKGATE_INSTALL_KERNEL_COMMAND_LINE) {
        throw '同目录内核进程已变化，拒绝停止。'
    }
    Assert-LinkgateProcessOwner $current $allowTaskSession
    Stop-Process -InputObject $p -Force
    if (-not $p.WaitForExit(10000)) { throw '同目录内核未退出，停止卸载。' }
}
`, values)
	if err == nil {
		fmt.Println("Linkgate 启动项已卸载。配置、令牌和日志未删除；其他目录的便携实例未停止。")
	}
	return err
}

func checkWindowsPorts(cfg *app.Config) error {
	var addresses []string
	if !cfg.Admin.Disabled {
		addresses = append(addresses, cfg.Admin.Listen)
	}
	for _, g := range cfg.Groups {
		addresses = append(addresses, g.Listen)
	}
	for _, address := range addresses {
		l, err := net.Listen("tcp", address)
		if err != nil {
			return fmt.Errorf("Linkgate 监听端口不可用（可能被旧实例或其他程序占用），请先退出旧实例并检查配置: %w", err)
		}
		l.Close()
	}
	return nil
}

func waitWindowsKernel(cfg *app.Config, configPath, kernelDir string, childDone <-chan error) error {
	startedAt := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for attempt := 1; ; attempt++ {
		last := probeWindowsKernel(ctx, cfg, configPath, kernelDir)
		if last == nil {
			return nil
		}
		fmt.Fprintf(os.Stderr, "[install-readiness +%s #%d] %s\n", time.Since(startedAt).Round(time.Millisecond), attempt, last)
		select {
		case err := <-childDone:
			if err != nil {
				return fmt.Errorf("内核就绪前退出，最后探测结果：%s；请检查内核日志: %w", last, err)
			}
			return fmt.Errorf("内核就绪前退出，最后探测结果：%w；请检查内核日志", last)
		case <-ctx.Done():
			return fmt.Errorf("内核未在 20 秒内通过管理接口检查，最后探测结果：%w；请检查内核日志与配置", last)
		case <-poll.C:
		}
	}
}
