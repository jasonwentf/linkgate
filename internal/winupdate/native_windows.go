//go:build windows

package winupdate

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	windowssetup "linkgate/deploy/windows"
	"linkgate/internal/app"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const innoKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\{A50359EB-9D85-4AFA-9113-A36D12C825EC}_is1`
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const recoveryValue = "LinkgateUpdateRecovery"

// Request is private recovery metadata, not an HTTP payload. The token is not
// included: the original token is kept in the hashed, access-controlled snapshot.
type Request struct {
	Selection                                   Selection
	Config, DataDir, TokenFile, BaseURL, Caller string
}

type Native struct {
	Request                 Request
	RequestPath             string
	root, installDir, token string
}

func command(ctx context.Context, executable string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd
}

func currentSID() (string, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", ErrIdentity
	}
	return user.User.Sid.String(), nil
}

func nativeAMD64() bool {
	var process, native uint16
	return windows.IsWow64Process2(windows.CurrentProcess(), &process, &native) == nil && native == 0x8664 // IMAGE_FILE_MACHINE_AMD64
}

func noReparse(filename string) bool {
	for p := filepath.Clean(filename); ; p = filepath.Dir(p) {
		name, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return false
		}
		attrs, err := windows.GetFileAttributes(name)
		if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
		if filepath.Dir(p) == p {
			return true
		}
	}
}

func CheckAvailable(config string) error {
	// A separate non-default binding is a hard deny, even if an old package
	// has since overwritten the AppId registration with the default location.
	binding, err := registry.OpenKey(registry.CURRENT_USER, `Software\Linkgate\Installer`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err == nil {
		_, _, valueErr := binding.GetStringValue("RootBinding")
		binding.Close()
		if !errors.Is(valueErr, registry.ErrNotExist) {
			return ErrIdentity
		}
	} else if !errors.Is(err, registry.ErrNotExist) {
		return ErrIdentity
	}
	executable, err := os.Executable()
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Linkgate")
	if err != nil || os.Getenv("LOCALAPPDATA") == "" || !nativeAMD64() || windows.GetCurrentProcessToken().IsElevated() ||
		!SamePath(executable, filepath.Join(dir, "linkgate-tray.exe")) || !noReparse(dir) || !noReparse(config) {
		return ErrIdentity
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, innoKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return ErrIdentity
	}
	defer key.Close()
	location, _, err := key.GetStringValue("InstallLocation")
	if err != nil || !SamePath(location, dir) {
		return ErrIdentity
	}
	for _, name := range []string{"linkgate.exe", "linkgate-tray.exe", "install-state.json", "unins000.exe", "unins000.dat"} {
		if !noReparse(filepath.Join(dir, name)) {
			return ErrIdentity
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, "install-state.json"))
	var state struct {
		Config string
		Tray   bool
	}
	if err != nil || json.Unmarshal(data, &state) != nil || !state.Tray || !SamePath(state.Config, config) {
		return ErrIdentity
	}
	return nil
}

func loadRequest(config string, selected Selection) (Request, error) {
	config, err := filepath.Abs(app.ExpandPath(config))
	if err != nil {
		return Request{}, ErrIdentity
	}
	if err := CheckAvailable(config); err != nil {
		return Request{}, err
	}
	cfg, err := app.Load(config)
	if err != nil || cfg.Admin.Disabled {
		return Request{}, ErrIdentity
	}
	dataDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return Request{}, ErrIdentity
	}
	tokenFile := app.ExpandPath(cfg.Admin.TokenFile)
	if tokenFile == "" {
		tokenFile = filepath.Join(dataDir, "admin.token")
	}
	tokenFile, err = filepath.Abs(tokenFile)
	if err != nil || !noReparse(tokenFile) {
		return Request{}, ErrIdentity
	}
	host, port, err := net.SplitHostPort(cfg.Admin.Listen)
	if err != nil {
		return Request{}, ErrIdentity
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return Request{}, ErrIdentity
	}
	caller, err := os.Executable()
	if err != nil {
		return Request{}, ErrIdentity
	}
	return Request{Selection: selected, Config: config, DataDir: dataDir, TokenFile: tokenFile,
		BaseURL: "http://" + net.JoinHostPort(host, port), Caller: caller}, nil
}

// Prepare creates a separate copy of the OLD tray and embeds its own recovery
// implementation. No installed process or startup entry is changed here.
func Prepare(ctx context.Context, config string, selected Selection) (string, error) {
	request, err := loadRequest(config, selected)
	if err != nil {
		return "", err
	}
	tx, err := app.OpenUpdateTransaction(request.DataDir, nil)
	if err != nil {
		return "", err
	}
	defer tx.Close()
	j := tx.Journal()
	if !selected.Matches(j) || j.Phase != app.UpdateVerified {
		return "", ErrSelection
	}
	verified, err := tx.Verified()
	if err != nil || verified.Candidate.Trust != app.UpdateTrustSigned {
		return "", ErrSelection
	}
	root, err := tx.NewSnapshotDirectory()
	if err != nil {
		return "", err
	}
	for _, name := range []string{"common.ps1", "transaction.ps1", "update-functions.ps1", "update-bridge.ps1"} {
		data, err := windowssetup.RecoveryScripts.ReadFile(name)
		if err != nil || writePrivate(filepath.Join(root, name), data) != nil {
			return "", ErrPlatform
		}
	}
	source, err := os.Open(request.Caller)
	if err != nil {
		return "", ErrIdentity
	}
	defer source.Close()
	target, err := os.OpenFile(filepath.Join(root, "update-helper.exe"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return "", ErrPlatform
	}
	_, copyErr := io.Copy(target, source)
	syncErr, closeErr := target.Sync(), target.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil {
		return "", ErrPlatform
	}
	data, _ := json.Marshal(request)
	requestPath := filepath.Join(root, "request.json")
	file, err := os.OpenFile(requestPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", ErrPlatform
	}
	_, writeErr := file.Write(data)
	syncErr, closeErr = file.Sync(), file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return "", ErrPlatform
	}
	// Full preflight before reporting a successful local handoff.
	n, err := Open(requestPath)
	if err != nil {
		return "", err
	}
	identity, err := n.readIdentity(ctx, true)
	if err != nil {
		return "", err
	}
	if app.VerifyWindowsUpdateManifest(verified, identity.InnoVersion) != nil {
		return "", ErrSelection
	}
	return requestPath, nil
}

func writePrivate(filename string, data []byte) error {
	file, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ErrPlatform
	}
	_, writeErr := file.Write(data)
	syncErr, closeErr := file.Sync(), file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return ErrPlatform
	}
	return nil
}

func Launch(requestPath string, recoverOnly bool) error {
	args := []string{"-linkgate-update-helper", requestPath}
	if recoverOnly {
		args = append(args, "-recover")
	}
	cmd := command(context.Background(), filepath.Join(filepath.Dir(requestPath), "update-helper.exe"), args...)
	if err := cmd.Start(); err != nil {
		return ErrPlatform
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func Open(requestPath string) (*Native, error) {
	info, err := os.Lstat(requestPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 || !noReparse(requestPath) {
		return nil, ErrIdentity
	}
	data, err := os.ReadFile(requestPath)
	if err != nil {
		return nil, ErrIdentity
	}
	var request Request
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, ErrIdentity
	}
	root := filepath.Dir(requestPath)
	if filepath.Dir(root) != filepath.Join(request.DataDir, "updates") || !strings.HasPrefix(filepath.Base(root), "snapshot-") ||
		!filepath.IsAbs(request.Config) || !filepath.IsAbs(request.TokenFile) || !nativeAMD64() || windows.GetCurrentProcessToken().IsElevated() {
		return nil, ErrIdentity
	}
	installDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "Linkgate")
	if !SamePath(request.Caller, filepath.Join(installDir, "linkgate-tray.exe")) || !noReparse(installDir) {
		return nil, ErrIdentity
	}
	tokenPath := request.TokenFile
	journal, err := app.ReadUpdateJournal(request.DataDir)
	if err != nil {
		return nil, ErrIdentity
	}
	if journal != nil && request.Selection.Matches(journal) && journal.Snapshot != nil {
		if ValidateSnapshot(*journal.Snapshot) != nil {
			return nil, ErrSnapshot
		}
		tokenPath = filepath.Join(journal.Snapshot.Directory, "token.original")
	}
	tokenData, err := os.ReadFile(tokenPath)
	if err != nil {
		return nil, ErrIdentity
	}
	token := strings.TrimSpace(string(tokenData))
	if _, err := app.NewUpdateAdminHealthProbe(request.BaseURL, token, func(context.Context) (app.UpdateHealthObservation, error) { return app.UpdateHealthObservation{}, nil }); err != nil {
		return nil, ErrIdentity
	}
	return &Native{Request: request, RequestPath: requestPath, root: root, installDir: installDir, token: token}, nil
}

func (n *Native) bridge(ctx context.Context, action, snapshot string, result any) error {
	executable := filepath.Join(os.Getenv("WINDIR"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	cmd := command(ctx, executable, "-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(n.root, "update-bridge.ps1"), "-Action", action)
	cmd.Env = append(os.Environ(), "LINKGATE_UPDATE_REQUEST="+n.RequestPath, "LINKGATE_UPDATE_SNAPSHOT="+snapshot)
	// Never combine stderr into JSON or surface native exception text.
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil || out.Len() > 1<<20 {
		return ErrPlatform
	}
	if result != nil && json.Unmarshal(bytes.TrimPrefix(out.Bytes(), []byte{0xef, 0xbb, 0xbf}), result) != nil {
		return ErrPlatform
	}
	return nil
}

type processCommand struct {
	PID         int
	CommandLine string
}
type inspection struct {
	InnoDir, InnoVersion, Config string
	HasTray                      bool
	Processes                    []processCommand
}

func processConfig(commandLine string) string {
	args, err := windows.DecomposeCommandLine(commandLine)
	if err != nil || len(args) != 3 || args[1] != "-config" || !filepath.IsAbs(args[2]) {
		return ""
	}
	return filepath.Clean(args[2])
}

func (n *Native) readIdentity(ctx context.Context, full bool) (Identity, error) {
	var raw inspection
	action := "Inspect"
	if !full {
		action = "Ownership"
	}
	if err := n.bridge(ctx, action, "", &raw); err != nil {
		return Identity{}, err
	}
	sid, err := currentSID()
	if err != nil {
		return Identity{}, err
	}
	i := Identity{SID: sid, Architecture: "amd64", InstallDir: n.installDir, DefaultDir: n.installDir,
		InnoDir: raw.InnoDir, InnoVersion: raw.InnoVersion, Config: n.Request.Config, MetadataConfig: raw.Config,
		Caller: n.Request.Caller, HasTray: raw.HasTray, Elevated: windows.GetCurrentProcessToken().IsElevated()}
	seen := map[string]bool{}
	for _, entry := range raw.Processes {
		p, err := processIdentity(entry.PID)
		if err != nil || p.Owner != sid || processConfig(entry.CommandLine) == "" || !SamePath(processConfig(entry.CommandLine), n.Request.Config) {
			return Identity{}, ErrIdentity
		}
		name := strings.ToLower(filepath.Base(p.Executable))
		if seen[name] || !SamePath(p.Executable, filepath.Join(n.installDir, name)) {
			return Identity{}, ErrIdentity
		}
		seen[name] = true
		if name == "linkgate.exe" {
			i.Kernel, i.KernelConfig = p, n.Request.Config
		} else if name == "linkgate-tray.exe" {
			i.Tray, i.TrayConfig = p, n.Request.Config
		} else {
			return Identity{}, ErrIdentity
		}
	}
	pid, err := listenerPID(n.Request.BaseURL)
	if err == nil {
		i.SocketPID = pid
	} else if full {
		return Identity{}, ErrIdentity
	}
	if !full {
		if i.SocketPID != 0 && i.SocketPID != i.Kernel.PID {
			return Identity{}, ErrIdentity
		}
		return i, nil
	}
	if err := ValidateIdentity(i); err != nil {
		return Identity{}, err
	}
	return i, nil
}

func (n *Native) Baseline(ctx context.Context) (app.UpdateBaseline, error) {
	i, err := n.readIdentity(ctx, true)
	if err != nil {
		return app.UpdateBaseline{}, err
	}
	config, err := FileDigest(n.Request.Config)
	if err != nil {
		return app.UpdateBaseline{}, err
	}
	program, err := FileDigest(filepath.Join(n.installDir, "linkgate.exe"))
	if err != nil {
		return app.UpdateBaseline{}, err
	}
	expected := app.UpdateHealthExpectation{Version: i.InnoVersion, ConfigPath: n.Request.Config, ConfigSHA256: config.SHA256,
		Process: i.Kernel, Components: components()}
	probe, err := n.probe(i, config.SHA256, nil)
	if err != nil {
		return app.UpdateBaseline{}, err
	}
	if err = app.CheckUpdateHealth(ctx, expected, probe); err != nil {
		return app.UpdateBaseline{}, err
	}
	return app.UpdateBaseline{Channel: app.UpdateWindowsInno, Version: i.InnoVersion, ProgramSHA256: program.SHA256,
		Process: i.Kernel, ConfigPath: n.Request.Config, ConfigSHA256: config.SHA256, LaunchMethod: "windows-inno-per-user",
		Components: components(), Healthy: true}, nil
}

func components() []app.UpdateComponentState {
	return []app.UpdateComponentState{{Name: "kernel", Running: true}, {Name: "tray", Running: true}}
}

func (n *Native) probe(i Identity, configDigest string, target *app.UpdateJournal) (app.UpdateHealthProbe, error) {
	return app.NewUpdateAdminHealthProbe(n.Request.BaseURL, n.token, func(ctx context.Context) (app.UpdateHealthObservation, error) {
		if ctx.Err() != nil {
			return app.UpdateHealthObservation{}, ErrPlatform
		}
		kernel, err := processIdentity(i.Kernel.PID)
		if err != nil || kernel != i.Kernel {
			return app.UpdateHealthObservation{}, ErrIdentity
		}
		tray, err := processIdentity(i.Tray.PID)
		if err != nil || tray != i.Tray {
			return app.UpdateHealthObservation{}, ErrIdentity
		}
		pid, err := listenerPID(n.Request.BaseURL)
		if err != nil || pid != kernel.PID {
			return app.UpdateHealthObservation{}, ErrIdentity
		}
		config, err := FileDigest(n.Request.Config)
		if err != nil || config.SHA256 != configDigest {
			return app.UpdateHealthObservation{}, ErrIdentity
		}
		if target != nil && !n.targetFiles(*target) {
			return app.UpdateHealthObservation{}, ErrIdentity
		}
		return app.UpdateHealthObservation{ConfigSHA256: config.SHA256, Process: kernel, Components: components()}, nil
	})
}

func (n *Native) Snapshot(ctx context.Context, directory string) (app.UpdateSnapshot, error) {
	if err := n.bridge(ctx, "Snapshot", directory, nil); err != nil {
		return app.UpdateSnapshot{}, err
	}
	return Inventory(directory)
}

func (n *Native) recoveryCommand() string {
	return windows.ComposeCommandLine([]string{filepath.Join(n.root, "update-helper.exe"), "-linkgate-update-helper", n.RequestPath, "-recover"})
}

func (n *Native) ArmRecovery(ctx context.Context, j app.UpdateJournal) error {
	if err := ValidateSnapshot(*j.Snapshot); err != nil {
		return err
	}
	for name, expected := range map[string]string{"config.original": j.Baseline.ConfigSHA256, "linkgate.exe": j.Baseline.ProgramSHA256} {
		digest, err := FileDigest(filepath.Join(j.Snapshot.Directory, name))
		if err != nil || digest.SHA256 != expected {
			return ErrSnapshot
		}
	}
	token, err := os.ReadFile(filepath.Join(j.Snapshot.Directory, "token.original"))
	if err != nil || strings.TrimSpace(string(token)) != n.token {
		return ErrSnapshot
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return ErrPlatform
	}
	defer key.Close()
	old, _, err := key.GetStringValue(recoveryValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) || old != "" && old != n.recoveryCommand() || len(windows.StringToUTF16(n.recoveryCommand())) > 260 {
		return ErrIdentity
	}
	if key.SetStringValue(recoveryValue, n.recoveryCommand()) != nil || flushRegistry(key) != nil {
		return ErrPlatform
	}
	return nil
}

func (n *Native) Install(ctx context.Context, verified app.VerifiedUpdate, j app.UpdateJournal) error {
	if j.Baseline == nil || app.VerifyWindowsUpdateManifest(verified, j.Baseline.Version) != nil {
		return ErrSelection
	}
	// Pin the exact verified file against writers and unlink/replacement for the
	// whole Setup run. Rehash under this handle before executing the local path.
	filename := filepath.Join(verified.Directory, verified.Candidate.AssetName)
	name, err := windows.UTF16PtrFromString(filename)
	if err != nil {
		return ErrSelection
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return ErrPlatform
	}
	defer windows.CloseHandle(handle)
	digest, err := FileDigest(filename)
	if err != nil || digest.SHA256 != verified.Candidate.SHA256 || digest.Size != verified.Candidate.Size {
		return ErrSelection
	}
	identity, err := n.readIdentity(ctx, true)
	if err != nil || identity.Kernel != j.Baseline.Process || identity.InnoVersion != j.Baseline.Version {
		return ErrIdentity
	}
	args, err := InnoArguments(j.Snapshot.Directory)
	if err != nil {
		return err
	}
	// Do not use CommandContext here: killing just the Setup loader can leave its
	// child copying files while rollback starts. Wait for Setup's complete exit.
	cmd := exec.Command(filename, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if cmd.Run() != nil {
		return ErrPlatform
	}
	if !n.targetFiles(j) {
		return ErrPlatform
	}
	return nil
}

func (n *Native) Start(ctx context.Context, j app.UpdateJournal) error {
	return n.bridge(ctx, "Start", j.Snapshot.Directory, nil)
}

func (n *Native) Health(ctx context.Context, j app.UpdateJournal) (app.UpdateHealthExpectation, app.UpdateHealthProbe, error) {
	deadline, cancel := context.WithTimeout(ctx, app.UpdateHealthBudget)
	defer cancel()
	for {
		i, err := n.readIdentity(deadline, true)
		if err == nil && n.targetFiles(j) {
			probe, err := n.probe(i, j.Baseline.ConfigSHA256, &j)
			return app.UpdateHealthExpectation{Version: j.Verified.Candidate.Version, ConfigPath: j.Baseline.ConfigPath,
				ConfigSHA256: j.Baseline.ConfigSHA256, Process: i.Kernel, Components: j.Baseline.Components}, probe, err
		}
		select {
		case <-deadline.Done():
			return app.UpdateHealthExpectation{}, nil, ErrPlatform
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (n *Native) targetFiles(j app.UpdateJournal) bool {
	if j.Snapshot == nil {
		return false
	}
	var files []app.UpdateFile
	data, err := os.ReadFile(filepath.Join(j.Snapshot.Directory, "target.json"))
	if err != nil || len(data) > 64<<10 || json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &files) != nil || len(files) != 2 {
		return false
	}
	seen := map[string]bool{}
	for _, f := range files {
		if (f.Name != "linkgate.exe" && f.Name != "linkgate-tray.exe") || seen[f.Name] {
			return false
		}
		seen[f.Name] = true
		got, err := FileDigest(filepath.Join(n.installDir, f.Name))
		if err != nil || got != f {
			return false
		}
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, innoKey, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer key.Close()
	version, _, err := key.GetStringValue("DisplayVersion")
	return err == nil && version == j.Verified.Candidate.Version
}

func (n *Native) originalFiles(j app.UpdateJournal) bool {
	for _, f := range j.Snapshot.Files {
		destination := ""
		switch f.Name {
		case "config.original":
			destination = n.Request.Config
		case "token.original":
			destination = n.Request.TokenFile
		case "linkgate.exe", "linkgate-tray.exe", "install-state.json", "common.ps1", "transaction.ps1", "setup-helper.ps1", "update-functions.ps1", "unins000.exe", "unins000.dat", "unins000.msg":
			destination = filepath.Join(n.installDir, f.Name)
		}
		if destination == "" {
			continue
		}
		got, err := FileDigest(destination)
		if err != nil || got.Size != f.Size || got.SHA256 != f.SHA256 {
			return false
		}
	}
	return true
}

func (n *Native) Recovery() app.UpdateRecoveryHooks {
	return app.UpdateRecoveryHooks{
		Observe: func(ctx context.Context, j app.UpdateJournal) (app.UpdateRecoveryObservation, error) {
			if j.Snapshot == nil || ValidateSnapshot(*j.Snapshot) != nil {
				return app.UpdateRecoveryObservation{}, ErrSnapshot
			}
			token, err := os.ReadFile(filepath.Join(j.Snapshot.Directory, "token.original"))
			if err != nil {
				return app.UpdateRecoveryObservation{}, ErrSnapshot
			}
			n.token = strings.TrimSpace(string(token))
			identity, err := n.readIdentity(ctx, false)
			if err != nil || identity.SID != j.Baseline.Process.Owner {
				return app.UpdateRecoveryObservation{}, ErrIdentity
			}
			observation := app.UpdateRecoveryObservation{OriginalFiles: n.originalFiles(j), TargetFiles: n.targetFiles(j)}
			if observation.OriginalFiles {
				var registration bool
				if n.bridge(ctx, "Registration", j.Snapshot.Directory, &registration) == nil && registration {
					if j.Phase == app.UpdateSnapshotReady && (identity.Kernel.PID == 0 || identity.Tray.PID == 0) {
						// ArmRecovery can be interrupted before switching. Original bytes and
						// registration are intact; on next sign-in, restore only the old runtime.
						if n.bridge(ctx, "Start", j.Snapshot.Directory, nil) != nil {
							return observation, nil
						}
						wait, cancel := context.WithTimeout(ctx, app.UpdateHealthBudget)
						defer cancel()
						ctx = wait
						for ctx.Err() == nil {
							if _, err := n.readIdentity(ctx, true); err == nil {
								break
							}
							select {
							case <-ctx.Done():
							case <-time.After(250 * time.Millisecond):
							}
						}
					}
					i, err := n.readIdentity(ctx, true)
					if err == nil {
						probe, err := n.probe(i, j.Baseline.ConfigSHA256, nil)
						if err == nil {
							observation.OriginalRuntime = app.CheckUpdateHealth(ctx, app.UpdateHealthExpectation{Version: j.Baseline.Version, ConfigPath: j.Baseline.ConfigPath,
								ConfigSHA256: j.Baseline.ConfigSHA256, Process: i.Kernel, Components: j.Baseline.Components}, probe) == nil
						}
					}
				}
			}
			return observation, nil
		},
		TargetHealth: n.Health,
		Restore: func(ctx context.Context, j app.UpdateJournal) error {
			if ValidateSnapshot(*j.Snapshot) != nil {
				return ErrSnapshot
			}
			return n.bridge(ctx, "Restore", j.Snapshot.Directory, nil)
		},
	}
}

func (n *Native) Finish(ctx context.Context, j app.UpdateJournal) error {
	if j.Phase != app.UpdateCommitted && j.Phase != app.UpdateRestored {
		return ErrPlatform
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrPlatform
	}
	defer key.Close()
	value, _, err := key.GetStringValue(recoveryValue)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil || value != n.recoveryCommand() {
		return ErrIdentity
	}
	if key.DeleteValue(recoveryValue) != nil || flushRegistry(key) != nil {
		return ErrPlatform
	}
	return nil
}

// PendingRecovery is queried before ordinary tray bootstrap. A login launch
// yields to the persisted helper; an explicitly started target tray may bootstrap.
func PendingRecovery() (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", ErrIdentity
	}
	defer key.Close()
	value, _, err := key.GetStringValue(recoveryValue)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", ErrIdentity
	}
	args, err := windows.DecomposeCommandLine(value)
	if err != nil || len(args) != 4 || args[1] != "-linkgate-update-helper" || args[3] != "-recover" {
		return "", ErrIdentity
	}
	n, err := Open(args[2])
	if err != nil || n.recoveryCommand() != value {
		return "", ErrIdentity
	}
	j, err := app.ReadUpdateJournal(n.Request.DataDir)
	if err != nil || !n.Request.Selection.Matches(j) {
		return "", ErrIdentity
	}
	if os.Getenv("LINKGATE_UPDATE_START") == j.ID && (j.Phase == app.UpdateSnapshotReady || j.Phase == app.UpdateVerifying || j.Phase == app.UpdateRestoring) {
		return "", nil
	}
	return n.RequestPath, nil
}

func processIdentity(pid int) (app.UpdateProcessIdentity, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return app.UpdateProcessIdentity{}, ErrIdentity
	}
	defer windows.CloseHandle(h)
	var size uint32 = 32768
	image := make([]uint16, size)
	if windows.QueryFullProcessImageName(h, 0, &image[0], &size) != nil {
		return app.UpdateProcessIdentity{}, ErrIdentity
	}
	var token windows.Token
	if windows.OpenProcessToken(h, windows.TOKEN_QUERY, &token) != nil {
		return app.UpdateProcessIdentity{}, ErrIdentity
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return app.UpdateProcessIdentity{}, ErrIdentity
	}
	var created, exited, kernel, used windows.Filetime
	if windows.GetProcessTimes(h, &created, &exited, &kernel, &used) != nil || exited.HighDateTime != 0 || exited.LowDateTime != 0 {
		return app.UpdateProcessIdentity{}, ErrIdentity
	}
	return app.UpdateProcessIdentity{PID: pid, Instance: fmt.Sprintf("%d:%08x%08x", pid, created.HighDateTime, created.LowDateTime), Owner: user.User.Sid.String(), Executable: windows.UTF16ToString(image[:size])}, nil
}

// GetExtendedTcpTable binds health to the actual listening PID, not an HTTP
// response claiming a path. Both IPv4 and IPv6 owner-PID listener tables are used.
func listenerPID(base string) (int, error) {
	u, err := url.Parse(base)
	if err != nil {
		return 0, ErrIdentity
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return 0, ErrIdentity
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return 0, ErrIdentity
	}
	family, rowSize, portOffset, pidOffset := uint32(windows.AF_INET), 24, 8, 20
	if ip.To4() == nil {
		family, rowSize, portOffset, pidOffset = windows.AF_INET6, 56, 20, 52
	}
	proc := windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	var size uint32
	code, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(family), 3, 0)
	if code != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) || size < 4 || size > 16<<20 {
		return 0, ErrIdentity
	}
	data := make([]byte, size)
	code, _, _ = proc.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)), 0, uintptr(family), 3, 0)
	if code != 0 {
		return 0, ErrIdentity
	}
	count := int(binary.LittleEndian.Uint32(data[:4]))
	if count > (len(data)-4)/rowSize {
		return 0, ErrIdentity
	}
	found := 0
	for index := 0; index < count; index++ {
		row := data[4+index*rowSize : 4+(index+1)*rowSize]
		if int(binary.BigEndian.Uint16(row[portOffset:portOffset+2])) != port {
			continue
		}
		addr := net.IP(row[4:8])
		if family == windows.AF_INET6 {
			addr = net.IP(row[:16])
		}
		if !addr.IsUnspecified() && !addr.Equal(ip) {
			continue
		}
		pid := int(binary.LittleEndian.Uint32(row[pidOffset : pidOffset+4]))
		if found != 0 && found != pid {
			return 0, ErrIdentity
		}
		found = pid
	}
	if found == 0 {
		return 0, ErrIdentity
	}
	return found, nil
}

func (n *Native) RecoveryReady(ctx context.Context, j app.UpdateJournal) error {
	// A surviving Setup loader means a helper crash, not a power cycle. Never
	// restore files underneath Setup or consume the single rollback attempt.
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return ErrPlatform
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), j.Verified.Candidate.AssetName) {
			identity, err := processIdentity(int(entry.ProcessID))
			if err != nil || SamePath(identity.Executable, filepath.Join(j.Verified.Directory, j.Verified.Candidate.AssetName)) {
				return errors.New("安装器仍在运行；保留事务，稍后由本机恢复入口重试")
			}
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return ErrPlatform
	}
	return ctx.Err()
}

func flushRegistry(key registry.Key) error {
	code, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey").Call(uintptr(key))
	if code != 0 {
		return ErrPlatform
	}
	return nil
}
