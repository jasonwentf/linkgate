package main

import (
	"strings"
	"testing"
)

func TestWindowsImmediateStartDoesNotDependOnTray(t *testing.T) {
	installer := readSilentInstallerSource(t, "cmd/linkgate/install_windows.go")
	branch := strings.Index(installer, "if windowsInstall.start && windowsInstall.tray {")
	kernel := strings.Index(installer, "ensureWindowsInstalledKernel(cfg, configPath, values)")
	tray := strings.Index(installer, "Start-Process -FilePath $env:LINKGATE_INSTALL_TRAY")
	if branch < 0 || kernel <= branch || tray <= kernel {
		t.Fatal("immediate install must start and check the kernel before starting the tray")
	}
	shared := readSilentInstallerSource(t, "cmd/internal/winkernel/process_windows.go")
	if !strings.Contains(shared, "CreationFlags: windows.CREATE_NO_WINDOW") || strings.Contains(shared, "DETACHED_PROCESS") {
		t.Fatal("only the shared kernel launcher should use CREATE_NO_WINDOW")
	}
	traySource := readSilentInstallerSource(t, "cmd/linkgate-tray/bootstrap_windows.go")
	if !strings.Contains(installer, "winkernel.Remember(") || !strings.Contains(traySource, "winkernel.StopRemembered(") {
		t.Fatal("the tray must be able to stop an installer-started kernel")
	}
}

func TestWindowsTrayRegistrationAndPersistentDiagnosticContract(t *testing.T) {
	windows := readSilentInstallerSource(t, "cmd/linkgate/install_windows.go")
	for _, want := range []string{"cleanupWindowsLegacyTask", "Get-ScheduledTask", "$owner -ne $sid", "Disable-ScheduledTask", "Stop-ScheduledTask", "Unregister-ScheduledTask", "windowsTrayRegistration", "RegistrationMethod = $env:LINKGATE_INSTALL_REGISTRATION_METHOD", "install-state.json", "decodeWindowsOutput(out)"} {
		if !strings.Contains(windows, want) {
			t.Fatalf("missing tray installation or legacy task cleanup: %s", want)
		}
	}
	for _, forbidden := range []string{"Register-ScheduledTask", "New-ScheduledTaskAction", `"/Create"`, "CREATE_NO_WINDOW"} {
		if strings.Contains(windows, forbidden) {
			t.Fatalf("invalid installation subprocess behavior: %s", forbidden)
		}
	}
	helper := readSilentInstallerSource(t, "deploy/windows/setup-helper.ps1")
	for _, want := range []string{"[Console]::OutputEncoding = [Text.Encoding]::UTF8", "RedirectStandardError = $true", "ReadToEndAsync()", "Save-InstallerError $message $ErrorFile $InstallDir", "'.linkgate\\install-errors'", "Set-Content -LiteralPath $destination -Encoding UTF8", "StandardErrorEncoding = [Text.Encoding]::UTF8"} {
		if !strings.Contains(helper, want) {
			t.Fatalf("missing complete/durable error contract: %s", want)
		}
	}
	iss := readSilentInstallerSource(t, "deploy/windows/linkgate.iss")
	for _, want := range []string{"PersistentErrorPath(ErrorFile)", "LoadStringsFromFile(Path, Lines)", "RecordHelperDiagnostic(ErrorFile)", "CheckLaunchResult", "CheckSilentLaunchResult"} {
		if !strings.Contains(iss, want) {
			t.Fatalf("missing installation diagnostic/prompt: %s", want)
		}
	}
	if strings.Contains(iss, "CheckRegistrationWarning") || strings.Contains(iss, "关闭该窗口会停止内核") {
		t.Fatal("tray-supervised installation must not show the legacy task fallback warning")
	}
	if strings.Contains(iss, "错误详情：' + ErrorFile") || strings.Contains(iss, "错误日志：' + ErrorFile") {
		t.Fatal("user prompt points to temporary deleted logs")
	}
	workflow := readSilentInstallerSource(t, ".github/workflows/release-windows.yml")
	if !strings.Contains(workflow, "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -File deploy/windows/diagnostics_test.ps1") {
		t.Fatal("diagnostic regression must run with Windows PowerShell 5.1")
	}
}
