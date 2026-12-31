package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestWindowsPackagingContract(t *testing.T) {
	root := filepath.Join("..", "..")
	data, err := os.ReadFile(filepath.Join(root, ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Archives []struct {
			ID        string   `yaml:"id"`
			Formats   []string `yaml:"formats"`
			Overrides []struct {
				OS      string   `yaml:"goos"`
				Formats []string `yaml:"formats"`
			} `yaml:"format_overrides"`
			Files []yaml.Node `yaml:"files"`
		} `yaml:"archives"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Archives) != 2 {
		t.Fatalf("expected two platform archives: %d", len(cfg.Archives))
	}
	for _, archive := range cfg.Archives {
		formats := func(os string) string {
			for _, override := range archive.Overrides {
				if override.OS == os {
					return strings.Join(override.Formats, ",")
				}
			}
			return strings.Join(archive.Formats, ",")
		}
		if archive.ID == "windows-pkg" {
			if formats("windows") != "zip" || formats("darwin") != "none" || formats("linux") != "none" {
				t.Fatal("Windows archive includes another OS")
			}
		} else if archive.ID == "unix-pkg" {
			if formats("windows") != "none" || formats("darwin") != "tar.gz" || formats("linux") != "tar.gz" {
				t.Fatal("Unix archive includes Windows")
			}
		} else {
			t.Fatalf("unexpected archive %s", archive.ID)
		}
		for _, node := range archive.Files {
			source := node.Value
			if node.Kind == yaml.MappingNode {
				var file struct {
					Source string `yaml:"src"`
				}
				if err := node.Decode(&file); err != nil {
					t.Fatal(err)
				}
				source = file.Source
			}
			files, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(source)))
			if err != nil || len(files) == 0 {
				t.Fatalf("missing archive source %s", source)
			}
			for _, file := range files {
				if strings.HasSuffix(file, "_test.ps1") || strings.HasSuffix(file, "linkgate.iss") || strings.HasSuffix(file, "setup-helper.ps1") {
					t.Fatalf("developer/installer-only file included in ZIP: %s", file)
				}
				if archive.ID == "windows-pkg" && strings.HasSuffix(file, ".service") {
					t.Fatal("Unix service in Windows ZIP")
				}
				if archive.ID == "unix-pkg" && (strings.HasSuffix(file, ".ps1") || strings.HasSuffix(file, ".bat")) {
					t.Fatal("Windows script in Unix archive")
				}
			}
		}
	}
}

// 这里只检查向导的结构与关键契约；真正 Pascal/Inno 编译由 windows-latest 的 ISCC 执行。
func TestInnoInstallerStaticContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "deploy", "windows", "linkgate.iss"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	for _, want := range []string{"PrivilegesRequired=lowest", `DefaultDirName={localappdata}\Linkgate`, "AppId={{", "OutputBaseFilename=Linkgate-Setup-{#MyAppVersion}-win64", "[Tasks]", "立即启动 Linkgate 并打开面板", "#ifdef LinkgateAcceptCustomRoot\nDisableDirPage=no\n#else\nDisableDirPage=yes\n#endif", "UsePreviousAppDir=no", "CurUninstallStepChanged", "-Phase Uninstall", "if FileExists(ExpandConstant('{app}\\linkgate.exe'))", "PrepareToInstall", "ewWaitUntilTerminated", "CurStep = ssInstall", "DeinitializeSetup", "{code:TrayArguments}"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing Inno contract: %s", want)
		}
	}
	for _, want := range []string{
		"function InitializeSetup", "function UpdateReadyMemo", "function NextButtonClick", "WizardForm.DirEdit.Text := RegisteredRoot",
		"WizardSilent and (CompareText(Target", "RunHelper('Reserve'", "PinCustomRoot(ExpandConstant('{app}'), BoundRoot)",
		"ValueName: \"RootBinding\"", "Flags: uninsdeletevalue", "已安装，未回滚", "只能用支持选盘的向导手工原位升级",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing custom root contract: %s", want)
		}
	}
	qaBlock := "#ifdef LinkgateAcceptCustomRoot\nOutputBaseFilename=Linkgate-Setup-{#MyAppVersion}-win64-root-qa-v3"
	qaStart := strings.Index(text, qaBlock)
	if qaStart < 0 {
		t.Fatal("missing opt-in QA v3 output name")
	}
	qa, _, _ := strings.Cut(text[qaStart:], "\n#else")
	if !strings.Contains(qa, "VersionInfoDescription=Linkgate Windows Root QA Contract v3") || strings.Count(text, "VersionInfoDescription=Linkgate Windows Root QA Contract v3") != 1 {
		t.Fatal("missing opt-in QA v3 PE contract")
	}
	_, uninstall, _ := strings.Cut(text, "procedure CurUninstallStepChanged")
	if !strings.Contains(uninstall, "KernelArgs := '-uninstall';\n    if CustomUninstall then KernelArgs := KernelArgs + ' -install-archive-uninstall';") ||
		!strings.Contains(uninstall, "if CustomUninstall and (ExitCode = 23) then") || !strings.Contains(uninstall, "else if ExitCode <> 0 then") {
		t.Fatal("default uninstall must not archive, custom may retain remnants, unsafe cleanup must still fail")
	}
	if !strings.Contains(text, "RunningUninstaller := ExpandConstant('{uninstallexe}')") || !strings.Contains(text, "'UninstallString', RegisteredCommand") {
		t.Fatal("custom uninstall must compare its executable against the registered command")
	}
	if strings.Contains(text, "#define LinkgateAcceptCustomRoot") || strings.Contains(text, "Target := ExpandConstant('{localappdata}") {
		t.Fatal("custom root was enabled by default or silently redirected")
	}
	reserve, pin, configure := strings.Index(text, "RunHelper('Reserve'"), strings.Index(text, "if not PinCustomRoot(ExpandConstant('{app}')"), strings.Index(text, "RunHelper('Configure'")
	if reserve < 0 || pin <= reserve || configure <= pin {
		t.Fatal("root must be reserved and held before Configure and automatic Inno file writes")
	}
	if strings.Contains(text, "\n[UninstallRun]\n") {
		t.Fatal("uninstall must have only one checked event entry")
	}
	if strings.Contains(text, "CurStep = ssPostInstall then begin") {
		t.Fatal("critical configuration must not run in the nonfatal post-install hook")
	}
	_, taskSection, _ := strings.Cut(text, "\n[Tasks]\n")
	taskSection, _, _ = strings.Cut(taskSection, "\n[")
	var tasks []string
	for _, line := range strings.Split(taskSection, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, ";") {
			tasks = append(tasks, line)
		}
	}
	if len(tasks) != 1 || !strings.HasPrefix(tasks[0], `Name: "autostart";`) || strings.Contains(tasks[0], "unchecked") {
		t.Fatalf("installer must offer a single default-checked autostart task: %q", tasks)
	}
	icon := filepath.Join("..", "..", "cmd", "linkgate-tray", "icons", "tray-win.ico")
	if _, err := os.Stat(icon); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsInstallerTransactionContract(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	helper := read("deploy/windows/setup-helper.ps1")
	start := strings.Index(helper, "if ($Phase -eq 'Prepare')")
	end := strings.Index(helper, "} elseif ($Phase -eq 'Rollback')")
	if start < 0 || end <= start {
		t.Fatal("missing read-only preparation phase")
	}
	prepare := helper[start:end]
	if !strings.Contains(prepare, "Set-Content -LiteralPath $OptionsFile") || strings.Contains(prepare, "Stop-LinkgateInstallation") || strings.Contains(prepare, "Remove-Item") || strings.Contains(prepare, "Unregister-ScheduledTask") {
		t.Fatal("preparation must save resolved options without changing live startup state")
	}
	_, configure, _ := strings.Cut(helper, "} elseif ($Phase -eq 'Configure')")
	snapshot := strings.Index(configure, "New-LinkgateSnapshot")
	stop := strings.Index(configure, "Stop-LinkgateInstallation")
	if snapshot < 0 || stop <= snapshot {
		t.Fatal("configuration must snapshot original state before stopping it")
	}
	attempt := strings.Index(helper, "    Start-InstallerRollbackAttempt $attempt")
	restore := strings.Index(helper, "    Restore-LinkgateSnapshot $InstallDir $SnapshotDir")
	if attempt < 0 || restore <= attempt || !strings.Contains(helper, "[IO.FileMode]::CreateNew") || !strings.Contains(helper, "$marker.Flush($true)") {
		t.Fatal("restore must persist its one-shot marker before changing state")
	}
	if strings.Count(helper, "Invoke-InstallerRollbackOnce $InstallDir $SnapshotDir") != 2 {
		t.Fatal("Configure and exit must use the same rollback gate")
	}
	if !strings.Contains(helper, "Restore-LinkgateSnapshot $InstallDir $SnapshotDir") {
		t.Fatal("configuration failure lacks rollback")
	}
	transaction := read("deploy/windows/transaction.ps1")
	for _, want := range []string{"Export-ScheduledTask", "task.xml", "tray.lnk", "install-state.json", "TaskEnabled", "TaskRunning", "KernelRunning", "TrayRunning", "$state.SID -ne $sid", "$state.InstallDir -ne", "Stop-LinkgateInstallation $InstallDir -RemoveTask"} {
		if !strings.Contains(transaction, want) {
			t.Fatalf("missing transaction snapshot/restore field: %s", want)
		}
	}
	workflow := read(".github/workflows/release-windows.yml")
	if strings.Contains(workflow, "--sort=-version") || !strings.Contains(workflow, "LINKGATE_TRIGGER_REF") || !strings.Contains(workflow, "$published.Count -ne 1") || !strings.Contains(workflow, "release.published_at") {
		t.Fatal("release tag is guessed instead of matched to a published release")
	}
}
