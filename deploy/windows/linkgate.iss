; 在仓库根目录执行 ISCC /DMyAppVersion=x.y.z /DBinaryDir=... deploy\windows\linkgate.iss
; 仅用于隔离验收：额外传 /DLinkgateAcceptCustomRoot=1（输出名带 -root-qa-v3；不要发布）。
#ifndef MyAppVersion
  #define MyAppVersion "0.0.0"
#endif
#ifndef BinaryDir
  #define BinaryDir "..\..\bin\windows-setup"
#endif

[Setup]
AppId={{A50359EB-9D85-4AFA-9113-A36D12C825EC}
AppName=Linkgate
AppVersion={#MyAppVersion}
AppPublisher=Linkgate
DefaultDirName={localappdata}\Linkgate
#ifdef LinkgateAcceptCustomRoot
DisableDirPage=no
#else
DisableDirPage=yes
#endif
AppendDefaultDirName=no
UsePreviousAppDir=no
DefaultGroupName=Linkgate
PrivilegesRequired=lowest
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
MinVersion=10.0
DisableProgramGroupPage=yes
DisableWelcomePage=no
WizardStyle=modern
LicenseFile=..\..\LICENSE
SetupIconFile=..\..\cmd\linkgate-tray\icons\tray-win.ico
UninstallDisplayIcon={app}\linkgate-tray.exe
OutputDir=..\..\dist\windows-setup
#ifdef LinkgateAcceptCustomRoot
OutputBaseFilename=Linkgate-Setup-{#MyAppVersion}-win64-root-qa-v3
; PE VERSIONINFO FileDescription: inspect offline; the filename alone is not the contract.
VersionInfoDescription=Linkgate Windows Root QA Contract v3
#else
OutputBaseFilename=Linkgate-Setup-{#MyAppVersion}-win64
#endif
Compression=lzma2
SolidCompression=yes
CloseApplications=no
RestartApplications=no
; Automatic update logs must not contain the Windows profile path. Explicit /LOG
; remains available for a disposable runner or a user's own troubleshooting.
SetupLogging=no
SetupMutex=Linkgate.Setup

[Languages]
Name: "english"; MessagesFile: "compiler:Default.isl"

[Messages]
ButtonBack=< 上一步(&B)
ButtonNext=下一步(&N) >
ButtonInstall=安装(&I)
ButtonFinish=完成(&F)
ButtonCancel=取消
WelcomeLabel1=欢迎使用 [name] 安装向导
WelcomeLabel2=本向导将为当前用户安装 [name/ver]。确认页会列出程序、数据与登录启动位置。%n%n升级前请先完成在途请求；安装会短暂停止本安装的托盘和内核，不移动配置、令牌或日志。
WizardSelectDir=选择安装位置
SelectDirDesc=将 [name] 安装在哪里？
SelectDirLabel3=首次安装可浏览本机固定 NTFS 盘。请输入已有父目录下的专用空目录（例如 D:\Apps\Linkgate），不要选择盘根、共享目录或已有文件的目录。
WizardSelectTasks=选择附加任务
SelectTasksDesc=选择是否在登录时启动 Linkgate。
SelectTasksLabel2=启用后，登录时托盘会无窗口启动内核；取消则不创建登录启动项，可在开始菜单手动启动。
WizardReady=准备安装
ReadyLabel1=已准备好在你的计算机上安装 [name]。
ReadyLabel2a=点击“安装”继续，或点击“上一步”修改设置。
WizardInstalling=正在安装
InstallingLabel=正在安装 [name]，请稍候。
FinishedHeadingLabel=[name] 安装完成
FinishedLabelNoIcons=Linkgate 已安装。也可以从开始菜单打开 Linkgate 托盘。
FinishedLabel=Linkgate 已安装。也可以从开始菜单打开 Linkgate 托盘。

[Tasks]
Name: "autostart"; Description: "登录后自动启动托盘和内核"

[Files]
Source: "{#BinaryDir}\linkgate.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#BinaryDir}\linkgate-tray.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "common.ps1"; DestDir: "{app}"; Flags: ignoreversion
Source: "transaction.ps1"; DestDir: "{app}"; Flags: ignoreversion
Source: "setup-helper.ps1"; DestDir: "{app}"; Flags: ignoreversion
Source: "update-functions.ps1"; DestDir: "{app}"; Flags: ignoreversion

[Registry]
; Separate HKCU binding lets new builds detect missing/overwritten AppId records.
Root: HKCU64; Subkey: "Software\Linkgate\Installer"; ValueType: string; ValueName: "RootBinding"; ValueData: "{code:RootBindingValue}"; Flags: uninsdeletevalue; Check: HasCustomBinding

[Icons]
Name: "{group}\Linkgate 托盘"; Filename: "{app}\linkgate-tray.exe"; Parameters: "{code:TrayArguments}"; WorkingDir: "{app}"
Name: "{group}\卸载 Linkgate"; Filename: "{uninstallexe}"

[Run]
Filename: "{sys}\WindowsPowerShell\v1.0\powershell.exe"; Parameters: "{code:SilentLaunchParameters}"; Flags: runhidden waituntilterminated; Check: ShouldLaunchSilently; AfterInstall: CheckSilentLaunchResult
Filename: "{sys}\WindowsPowerShell\v1.0\powershell.exe"; Parameters: "{code:LaunchParameters}"; Description: "立即启动 Linkgate 并打开面板"; Flags: postinstall runhidden waituntilterminated skipifsilent; AfterInstall: CheckLaunchResult

; 卸载只由 usUninstall 事件执行：需要检查返回码，并支持 EXE 缺失时的 helper 回退。

[Code]
type
  TInstallFileInfo = record
    Attributes: LongWord;
    CreatedLow, CreatedHigh, AccessLow, AccessHigh, WriteLow, WriteHigh: LongWord;
    Serial, SizeHigh, SizeLow, Links, IndexHigh, IndexLow: LongWord;
  end;

var
  ErrorFile: String;
  SnapshotDir: String;
  CommitAttempted: Boolean;
  InstallationCompleted: Boolean;
  SilentLaunchFailed: Boolean;
  AutostartChoice: String;
  UpdateTransaction: Boolean;
  RegisteredRoot, DiscoveredRoot, PreviewDir, RootTicket, BoundRoot: String;
  PreviewError, PreviewConfig: String;
  PayloadExtracted: Boolean;
  CustomUninstall: Boolean;
  RootLocks: array of LongWord;

function OpenLinkgatePath(Name: String; Access, Share, Security, Creation, Flags: LongWord; Template: LongWord): LongWord;
  external 'CreateFileW@kernel32.dll stdcall';
function LinkgateFileInfo(Handle: LongWord; var Info: TInstallFileInfo): LongWord;
  external 'GetFileInformationByHandle@kernel32.dll stdcall';
function CloseLinkgatePath(Handle: LongWord): LongWord;
  external 'CloseHandle@kernel32.dll stdcall';
function LinkgateVolumeName(Root, Buffer: String; Capacity: LongWord): LongWord;
  external 'GetVolumeNameForVolumeMountPointW@kernel32.dll stdcall';
function LinkgateDriveType(Root: String): LongWord;
  external 'GetDriveTypeW@kernel32.dll stdcall';

procedure CloseRootLocks;
var I: Integer;
begin
  for I := GetArrayLength(RootLocks) - 1 downto 0 do CloseLinkgatePath(RootLocks[I]);
  SetArrayLength(RootLocks, 0);
end;

function PinLinkgatePath(Path: String; Directory: Boolean; var Info: TInstallFileInfo): Boolean;
var H: LongWord; I: Integer;
begin
  Result := False;
  { OPEN_REPARSE_POINT, BACKUP_SEMANTICS, READ_DATA | READ_ATTRIBUTES, no FILE_SHARE_DELETE }
  H := OpenLinkgatePath(Path, $81, 3, 0, 3, $02200000, 0);
  if H = $FFFFFFFF then Exit;
  if (LinkgateFileInfo(H, Info) = 0) or ((Info.Attributes and $400) <> 0) or
    (((Info.Attributes and $10) <> 0) <> Directory) or (not Directory and (Info.Links <> 1)) then begin
    CloseLinkgatePath(H);
    Exit;
  end;
  I := GetArrayLength(RootLocks);
  SetArrayLength(RootLocks, I + 1);
  RootLocks[I] := H;
  Result := True;
end;

function HexDWORD(Value: LongWord): String;
var I: Integer; Digits: String;
begin
  Digits := '0123456789ABCDEF';
  Result := '';
  for I := 1 to 8 do begin
    Result := Digits[Integer(Value and $F) + 1] + Result;
    Value := Value shr 4;
  end;
end;

function BindingStamp(Volume: String; Info: TInstallFileInfo): String;
begin
  Result := Volume + ';' + HexDWORD(Info.Serial) + ';' + HexDWORD(Info.IndexHigh) + ';' +
    HexDWORD(Info.IndexLow) + ';' + HexDWORD(Info.CreatedHigh) + ';' + HexDWORD(Info.CreatedLow);
end;

function PinCustomRoot(Path, Stamp: String): Boolean;
var I: Integer; Drive, Volume: String; Info: TInstallFileInfo;
begin
  Result := False;
  if (Length(Path) < 4) or (Copy(Path, 2, 2) <> ':\') then Exit;
  Drive := Copy(Path, 1, 3);
  if LinkgateDriveType(Drive) <> 3 then Exit;
  SetLength(Volume, 128);
  for I := 1 to Length(Volume) do Volume[I] := ' ';
  if LinkgateVolumeName(Drive, Volume, Length(Volume)) = 0 then Exit;
  I := Pos(#0, Volume);
  if I > 0 then Volume := Copy(Volume, 1, I - 1);
  if not PinLinkgatePath(Drive, True, Info) then Exit;
  for I := 4 to Length(Path) do begin
    if Path[I] = '\' then
      if not PinLinkgatePath(Copy(Path, 1, I - 1), True, Info) then Exit;
  end;
  if not PinLinkgatePath(Path, True, Info) then Exit;
  Result := CompareText(BindingStamp(Volume, Info), Stamp) = 0;
end;

function HasCustomBinding: Boolean;
begin
  Result := (BoundRoot <> '') and (BoundRoot <> 'default');
end;

function RootBindingValue(Param: String): String;
begin
  Result := ExpandConstant('{app}') + '|' + BoundRoot;
end;

function ShouldLaunchSilently: Boolean;
begin
  Result := WizardSilent and not UpdateTransaction;
end;

function TaskListSelection(Tasks, Task, Selected: String): String;
var
  Token: String;
  Separator: Integer;
begin
  Tasks := Trim(Tasks);
  if Length(Tasks) >= 2 then
    if (Tasks[1] = '"') and (Tasks[Length(Tasks)] = '"') then
      Tasks := Copy(Tasks, 2, Length(Tasks) - 2);
  while Tasks <> '' do begin
    Separator := Pos(',', Tasks);
    if Separator = 0 then Separator := Length(Tasks) + 1;
    Token := Lowercase(Trim(Copy(Tasks, 1, Separator - 1)));
    Delete(Tasks, 1, Separator);
    if (Token = Lowercase(Task)) or (Token = '*' + Lowercase(Task)) then Selected := 'true';
    if Token = '!' + Lowercase(Task) then Selected := 'false';
  end;
  Result := Selected;
end;

procedure SelectStartup;
var
  I: Integer;
  Argument, Tasks, MergeTasks: String;
  HasTasks: Boolean;
begin
  AutostartChoice := 'keep';
  if not WizardSilent then begin
    if WizardIsTaskSelected('autostart') then AutostartChoice := 'true'
    else AutostartChoice := 'false';
    Exit;
  end;
  HasTasks := False;
  Tasks := '';
  MergeTasks := '';
  for I := 1 to ParamCount do begin
    Argument := ParamStr(I);
    if Pos('/TASKS=', Uppercase(Argument)) = 1 then begin
      HasTasks := True;
      Tasks := Copy(Argument, 8, Length(Argument));
    end;
    if Pos('/MERGETASKS=', Uppercase(Argument)) = 1 then
      MergeTasks := Copy(Argument, 13, Length(Argument));
  end;
  { 只识别新安装器的 autostart；旧 tray token 不参与选择。 }
  if HasTasks then AutostartChoice := TaskListSelection(Tasks, 'autostart', 'false');
  AutostartChoice := TaskListSelection(MergeTasks, 'autostart', AutostartChoice);
end;

function PreparedOptionsPath: String;
begin
  Result := ExpandConstant('{tmp}\linkgate-options.ini');
end;

function HelperParameters(Phase, HelperPath, InstallDir: String): String;
begin
  Result := '-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' + HelperPath +
    '" -Phase ' + Phase + ' -InstallDir "' + InstallDir +
    '" -Autostart ' + AutostartChoice +
    ' -OptionsFile "' + PreparedOptionsPath + '"' +
    ' -ErrorFile "' + ErrorFile + '" -SnapshotDir "' + SnapshotDir +
    '" -SourceDir "' + ExpandConstant('{tmp}') + '"';
  if UpdateTransaction then Result := Result + ' -UpdateTransaction';
#ifdef LinkgateAcceptCustomRoot
  Result := Result + ' -AllowCustomRoot';
#endif
  if (Phase = 'Prepare') and (RootTicket <> '') then Result := Result + ' -RootTicket "' + RootTicket + '"';
  if (Phase = 'Rollback') and (BoundRoot <> '') then Result := Result + ' -BoundRoot "' + BoundRoot + '"';
end;

function PersistentErrorPath(TemporaryPath: String): String;
var
  Name, Alternative: String;
begin
  Name := ExtractFileName(ExtractFileDir(TemporaryPath)) + '-' + ExtractFileName(TemporaryPath);
  Result := ExpandConstant('{userpf}\.linkgate\install-errors\') + Name;
  if (DiscoveredRoot <> '') and not HasCustomBinding then begin
    Alternative := DiscoveredRoot + '\logs\' + Name;
    if not FileExists(Result) and FileExists(Alternative) then Result := Alternative;
  end;
end;

procedure RecordHelperDiagnostic(TemporaryPath: String);
var
  Lines: TArrayOfString;
  I: Integer;
  Path: String;
begin
  Path := PersistentErrorPath(TemporaryPath);
  Log('Linkgate 持久诊断：' + Path);
  if not LoadStringsFromFile(Path, Lines) then
    if not LoadStringsFromFile(TemporaryPath, Lines) then Exit;
  for I := 0 to GetArrayLength(Lines) - 1 do Log(Lines[I]);
end;

function RunHelper(Phase, InstallDir: String): Boolean;
var
  ExitCode: Integer;
begin
  Result := False;
  if (Pos('"', InstallDir) <> 0) or (Pos(#13, InstallDir) <> 0) or (Pos(#10, InstallDir) <> 0) then Exit;
  if Copy(InstallDir, Length(InstallDir), 1) = '\' then InstallDir := InstallDir + '\';
  Result := Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'),
    HelperParameters(Phase, ExpandConstant('{tmp}\setup-helper.ps1'), InstallDir), '', SW_HIDE, ewWaitUntilTerminated, ExitCode);
  if Result then Result := ExitCode = 0;
  if not Result and (Phase <> 'Discover') and (Phase <> 'Preview') then RecordHelperDiagnostic(ErrorFile);
end;

procedure ExtractInstallerPayload;
begin
  if PayloadExtracted then Exit;
  ExtractTemporaryFile('setup-helper.ps1');
  ExtractTemporaryFile('update-functions.ps1');
  ExtractTemporaryFile('common.ps1');
  ExtractTemporaryFile('transaction.ps1');
  ExtractTemporaryFile('linkgate.exe');
  ExtractTemporaryFile('linkgate-tray.exe');
  PayloadExtracted := True;
end;

function ReadPreviewError(Fallback: String): String;
begin
  Result := GetIniString('Diagnostic', 'Message', Fallback, ErrorFile);
end;

function InitializeSetup: Boolean;
var State, DefaultDir: String;
begin
  Result := False;
  UpdateTransaction := ExpandConstant('{param:LINKGATEUPDATE|}') <> '';
  AutostartChoice := 'keep';
  DefaultDir := ExpandConstant('{localappdata}\Linkgate');
  ErrorFile := ExpandConstant('{tmp}\linkgate-discover-error.log');
  ExtractInstallerPayload;
  if not RunHelper('Discover', DefaultDir) then begin
    State := ReadPreviewError('无法核验原安装位置，安装已停止；不会改用默认盘。');
    Log(State);
    SuppressibleMsgBox(State, mbError, MB_OK, IDOK);
    Exit;
  end;
  State := GetIniString('Discovery', 'State', '', PreparedOptionsPath);
  DiscoveredRoot := GetIniString('Discovery', 'Root', '', PreparedOptionsPath);
  if (DiscoveredRoot = '') or ((State <> 'registered') and (State <> 'fresh')) then Exit;
  if State = 'registered' then RegisteredRoot := DiscoveredRoot;
  Result := True;
end;

procedure InitializeWizard;
begin
  { Do not overwrite /DIR overrides: explicitly conflicting paths must fail. }
  if (RegisteredRoot <> '') and (ExpandConstant('{param:DIR|}') = '') then
    WizardForm.DirEdit.Text := RegisteredRoot;
end;

function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := (PageID = wpSelectDir) and (RegisteredRoot <> '') and
    (CompareText(WizardDirValue, RegisteredRoot) = 0);
end;

function PreviewInstallDir: Boolean;
var Dir: String;
begin
  Dir := WizardDirValue;
  ErrorFile := ExpandConstant('{tmp}\linkgate-preview-error.log');
  if FileExists(ErrorFile) then DeleteFile(ErrorFile);
  Result := RunHelper('Preview', Dir);
  if Result then begin
    PreviewDir := Dir;
    RootTicket := GetIniString('Install', 'RootTicket', '', PreparedOptionsPath);
    PreviewConfig := GetIniString('Install', 'Config', '', PreparedOptionsPath);
    Result := (RootTicket <> '') and (PreviewConfig <> '');
  end;
  PreviewError := '';
  if not Result then begin
    PreviewDir := '';
    RootTicket := '';
    PreviewConfig := '';
    PreviewError := ReadPreviewError('无法核验选定位置。请选择固定 NTFS 盘上的专用空目录，或恢复原盘。');
  end;
end;

function NextButtonClick(CurPageID: Integer): Boolean;
begin
  Result := True;
  if (CurPageID = wpSelectDir) and not WizardSilent then begin
    Result := PreviewInstallDir;
    if not Result then MsgBox(PreviewError, mbError, MB_OK);
  end;
end;

function UpdateReadyMemo(Space, NewLine, MemoUserInfoInfo, MemoDirInfo, MemoTypeInfo,
  MemoComponentsInfo, MemoGroupInfo, MemoTasksInfo: String): String;
var Upgrade, Startup, Config: String;
begin
  if (PreviewDir <> WizardDirValue) or (RootTicket = '') then begin
    if not PreviewInstallDir then begin
      Result := PreviewError;
      Exit;
    end;
  end;
  Config := PreviewConfig;
  if WizardIsTaskSelected('autostart') then Startup := '登录后由托盘无窗口启动内核'
  else Startup := '不随登录启动；可从开始菜单手动打开';
  if CompareText(WizardDirValue, ExpandConstant('{localappdata}\Linkgate')) <> 0 then
    Upgrade := '只能用支持选盘的向导手工原位升级，不支持一键安装。'
  else Upgrade := '升级在原位置进行。';
  Result := '程序、卸载器与普通升级快照（卸载时归档安装器残留）：' + NewLine + Space + WizardDirValue + NewLine +
    '配置文件（沿用原位置）：' + NewLine + Space + Config + NewLine +
    '数据、令牌及内核日志：默认在用户目录 .linkgate；自定义路径沿用配置，不随程序移动。' + NewLine +
    '托盘日志和运行身份仍在 %LOCALAPPDATA%\Linkgate\logs；请求暂存默认用系统临时目录。' + NewLine +
    '登录项：' + Startup + '。是否立即启动在完成页另选。' + NewLine +
    '升级会暂停本安装的托盘和内核；请先完成在途请求。' + NewLine + Upgrade;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var ExternalSnapshot, Target: String;
begin
  Result := '';
  Target := ExpandConstant('{app}');
  ExternalSnapshot := ExpandConstant('{param:LINKGATEUPDATE|}');
  if UpdateTransaction and not WizardSilent then begin
    Result := '本机更新事务只能以静默模式运行。';
    Exit;
  end;
  if WizardSilent and (CompareText(Target, ExpandConstant('{localappdata}\Linkgate')) <> 0) then begin
    Result := '非默认目录仅支持交互向导手工原位安装或升级，不适用静默或一键安装。';
    Log(Result);
    Exit;
  end;
  if (PreviewDir <> '') and (CompareText(PreviewDir, Target) <> 0) then begin
    Result := '安装目录在检查后已改变，请取消并重新选择；不会改用默认盘。';
    Log(Result);
    Exit;
  end;
  SelectStartup;
  ErrorFile := ExpandConstant('{tmp}\linkgate-prepare-error.log');
  SnapshotDir := Target + '\backups\setup-' + GetDateTimeString('yyyymmdd-hhnnss-zzz', '-', ':');
  if UpdateTransaction then SnapshotDir := ExternalSnapshot;
  if not RunHelper('Prepare', Target) then
    Result := '安装前检查失败，未停止旧实例。请查看错误详情：' + PersistentErrorPath(ErrorFile);
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssInstall then begin
    { ssInstall 在自动复制前且异常致命；helper 显式复制 EXE、配置并负责失败回滚。 }
    ErrorFile := ExpandConstant('{tmp}\linkgate-reserve-error.log');
    if not RunHelper('Reserve', ExpandConstant('{app}')) then
      RaiseException('未能锁定安装目录，未停止旧实例：' + PersistentErrorPath(ErrorFile));
    BoundRoot := GetIniString('Install', 'BoundRoot', '', PreparedOptionsPath);
    if BoundRoot = '' then RaiseException('缺少预检目录身份，未停止旧实例。');
    if HasCustomBinding then
      if not PinCustomRoot(ExpandConstant('{app}'), BoundRoot) then
        RaiseException('安装卷或目录已变更，未停止旧实例；不会使用默认盘。');
    CommitAttempted := True;
    ErrorFile := ExpandConstant('{tmp}\linkgate-configure-error.log');
    if not RunHelper('Configure', ExpandConstant('{app}')) then
      RaiseException('安装提交失败，安装已中止。恢复结果与错误详情：' + PersistentErrorPath(ErrorFile));
  end;
  if CurStep = ssPostInstall then InstallationCompleted := True;
end;

procedure DeinitializeSetup;
begin
  if not UpdateTransaction and CommitAttempted and not InstallationCompleted and FileExists(SnapshotDir + '\mutation.txt') then begin
    if not FileExists(SnapshotDir + '\restored.txt') then begin
      if FileExists(SnapshotDir + '\restore-attempted.txt') then
        MsgBox('安装未完成，自动恢复已尝试，不会再次停止进程。请保留快照并手工修复：' + SnapshotDir, mbError, MB_OK)
      else begin
        ErrorFile := ExpandConstant('{tmp}\linkgate-rollback-error.log');
        if not RunHelper('Rollback', ExpandConstant('{app}')) then
          MsgBox('安装未完成，自动恢复失败。请保留快照：' + SnapshotDir + '。持久错误日志：' + PersistentErrorPath(ErrorFile), mbError, MB_OK);
      end;
    end;
  end;
  CloseRootLocks;
end;

function TrayArguments(Param: String): String;
var
  ConfigPath: String;
begin
  ConfigPath := GetIniString('Install', 'Config', ExpandConstant('{userpf}\.linkgate\config.yaml'), PreparedOptionsPath);
  Result := '-config "' + ConfigPath + '"';
end;

function LaunchParameters(Param: String): String;
begin
  ErrorFile := ExpandConstant('{tmp}\linkgate-launch-error.log');
  Result := HelperParameters('Launch', ExpandConstant('{tmp}\setup-helper.ps1'), ExpandConstant('{app}')) + ' -OpenPanel true';
end;

function SilentLaunchParameters(Param: String): String;
begin
  ErrorFile := ExpandConstant('{tmp}\linkgate-silent-launch-error.log');
  Result := HelperParameters('Launch', ExpandConstant('{tmp}\setup-helper.ps1'), ExpandConstant('{app}')) + ' -OpenPanel false';
end;

procedure CheckSilentLaunchResult;
begin
  SilentLaunchFailed := FileExists(ErrorFile) or FileExists(PersistentErrorPath(ErrorFile));
  if SilentLaunchFailed then RecordHelperDiagnostic(ErrorFile);
end;

function GetCustomSetupExitCode: Integer;
begin
  if SilentLaunchFailed then Result := 1 else Result := 0;
end;

function CheckUninstallRoot(Path: String): Boolean;
var Binding, Stamp, RunningUninstaller, RegisteredCommand: String; Info: TInstallFileInfo;
begin
  Result := False;
  if not RegQueryStringValue(HKCU64, 'Software\Linkgate\Installer', 'RootBinding', Binding) then Exit;
  if CompareText(Copy(Binding, 1, Length(Path) + 1), Path + '|') <> 0 then Exit;
  Stamp := Copy(Binding, Length(Path) + 2, Length(Binding));
  if not PinCustomRoot(Path, Stamp) then Exit;
  RunningUninstaller := ExpandConstant('{uninstallexe}');
  if not RegQueryStringValue(HKCU64, 'Software\Microsoft\Windows\CurrentVersion\Uninstall\{A50359EB-9D85-4AFA-9113-A36D12C825EC}_is1', 'UninstallString', RegisteredCommand) then Exit;
  if CompareText(RegisteredCommand, '"' + RunningUninstaller + '"') <> 0 then
    if (Pos(' ', RunningUninstaller) <> 0) or (CompareText(RegisteredCommand, RunningUninstaller) <> 0) then Exit;
  { Go also verifies the same-root registered executable and data companions. }
  { For a non-default installation do not run the fallback script from the target. }
  Result := PinLinkgatePath(Path + '\linkgate.exe', False, Info);
end;

function InitializeUninstall: Boolean;
var Path: String;
begin
  Path := ExpandConstant('{app}');
  Result := (CompareText(Path, ExpandConstant('{localappdata}\Linkgate')) = 0) and
    not RegValueExists(HKCU64, 'Software\Linkgate\Installer', 'RootBinding');
  CustomUninstall := not Result;
  if CustomUninstall then Result := CheckUninstallRoot(Path);
  if not Result then begin
    CloseRootLocks;
    SuppressibleMsgBox('卷、目录或程序身份无法核验，未清理启动项或安装文件。请恢复原盘和原安装。', mbError, MB_OK, IDOK);
  end;
end;

procedure DeinitializeUninstall;
begin
  CloseRootLocks;
end;

procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  ExitCode: Integer;
  Started: Boolean;
  Params, KernelArgs: String;
begin
  if CurUninstallStep = usUninstall then begin
    { 唯一卸载入口，异常致命；不再有第二次 [UninstallRun] 调用。 }
    KernelArgs := '-uninstall';
    if CustomUninstall then KernelArgs := KernelArgs + ' -install-archive-uninstall';
    if FileExists(ExpandConstant('{app}\linkgate.exe')) then
      Started := Exec(ExpandConstant('{app}\linkgate.exe'), KernelArgs, '', SW_HIDE, ewWaitUntilTerminated, ExitCode)
    else begin
      ErrorFile := ExpandConstant('{tmp}\linkgate-uninstall-error.log');
      Params := '-NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "' +
        ExpandConstant('{app}\setup-helper.ps1') + '" -Phase Uninstall -InstallDir "' +
        ExpandConstant('{app}') + '" -ErrorFile "' + ErrorFile + '"';
      Started := Exec(ExpandConstant('{sys}\WindowsPowerShell\v1.0\powershell.exe'), Params,
        '', SW_HIDE, ewWaitUntilTerminated, ExitCode);
    end;
    if not Started then RaiseException('无法清理 Linkgate 启动项，尚未删除安装文件。请检查安装目录后重试。');
    if CustomUninstall and (ExitCode = 23) then begin
      Log('Linkgate startup entries removed; unverified installer remnants retained.');
      SuppressibleMsgBox('启动项已清理；未能安全归档的安装残留会原样保留。本次只移除安装记录中的程序文件，请勿覆盖残留。', mbInformation, MB_OK, IDOK);
    end else if ExitCode <> 0 then
      RaiseException('Linkgate 启动项清理失败，尚未删除安装文件。请检查归属和数据重叠。');
    CloseRootLocks;
  end;
end;

procedure CheckLaunchResult;
begin
  if FileExists(ErrorFile) or FileExists(PersistentErrorPath(ErrorFile)) then begin
    RecordHelperDiagnostic(ErrorFile);
    MsgBox('Linkgate 已安装，未回滚；立即启动或打开面板未完成。请检查端口与内核日志，再从开始菜单重试。错误详情：' + PersistentErrorPath(ErrorFile), mbError, MB_OK);
  end;
end;
