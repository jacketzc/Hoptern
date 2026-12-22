[Setup]
; Stable across upgrades. Keep installed files separate from both user stores.
AppId=jacketzc.Hoptern
AppName=Hoptern
SetupIconFile=..\..\assets\brand\hoptern.ico
AppVersion={#AppVersion}
AppPublisher=Hoptern
AppPublisherURL=https://github.com/jacketzc/Hoptern
VersionInfoVersion={#NumericVersion}
VersionInfoProductVersion={#NumericVersion}
VersionInfoTextVersion={#AppVersion}
VersionInfoProductTextVersion={#AppVersion}
PrivilegesRequired=lowest
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
DefaultDirName={localappdata}\Programs\Hoptern
UninstallDisplayIcon={app}\Hoptern.exe
DisableProgramGroupPage=yes
CloseApplications=no
RestartApplications=no
WizardStyle=modern
Compression=lzma2
SolidCompression=yes

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "{#PayloadDir}\Hoptern.exe"; DestDir: "{app}"; Flags: ignoreversion; AfterInstall: ExeInstalled
Source: "{#PayloadDir}\ghostty-vt.dll"; DestDir: "{app}"; Flags: ignoreversion; AfterInstall: DllInstalled
Source: "{#PayloadDir}\LICENSES.txt"; DestDir: "{app}"; Flags: ignoreversion; BeforeInstall: CheckPayload
Source: "{#PayloadDir}\SHA256SUMS"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\Hoptern"; Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"
Name: "{userdesktop}\Hoptern"; Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Code]
var
  Blocked, ExeCopied, DllCopied, PayloadVerified: Boolean;

function GetUserDefaultUILanguage: Word;
  external 'GetUserDefaultUILanguage@kernel32.dll stdcall';
function OpenTarget(Name: String; Access, Share, Security, Creation, Flags, Template: DWORD): THandle;
  external 'CreateFileW@kernel32.dll stdcall';
function CloseTarget(Handle: THandle): Boolean;
  external 'CloseHandle@kernel32.dll stdcall';

function Localized(English, Chinese: String): String;
begin
  { The wizard only ships Default.isl. Use the Windows UI language directly. }
  if (GetUserDefaultUILanguage and $3FF) = 4 then
    Result := Chinese
  else
    Result := English;
end;

function RunningAtTarget(Path: String): Boolean;
var
  Locator, Service, Processes, Proc: Variant;
  I: Integer;
  Image: String;
begin
  Result := False;
  { Only attribute an actual conflict to Hoptern after matching the full image path.
    WMI is for the diagnostic only. Failure must never clear the file conflict. }
  try
    Locator := CreateOleObject('WbemScripting.SWbemLocator');
    Service := Locator.ConnectServer('.', 'root\CIMV2');
    Processes := Service.ExecQuery('SELECT ExecutablePath FROM Win32_Process WHERE Name = ''Hoptern.exe''');
    for I := 0 to Processes.Count - 1 do begin
      Proc := Processes.ItemIndex(I);
      if not VarIsNull(Proc.ExecutablePath) then begin
        Image := Proc.ExecutablePath;
        if CompareText(Image, Path) = 0 then begin
          Result := True;
          Exit;
        end;
      end;
    end;
  except
    Log('Hoptern preflight: cannot identify file owner');
  end;
end;

function CheckTarget(Name: String): String;
var
  Path, Reason: String;
  Handle: THandle;
  Error: DWORD;
begin
  Result := '';
  Path := ExpandConstant('{app}\') + Name;
  { GENERIC_WRITE, no sharing, OPEN_EXISTING. A mapped image denies write
    access even when the loader has already closed its original file handle. }
  Handle := OpenTarget(Path, $40000000, 0, 0, 3, 0, 0);
  if Handle <> THandle(-1) then begin
    CloseTarget(Handle);
    Exit;
  end;
  Error := DLLGetLastError;
  if (Error = 2) or (Error = 3) then Exit; { File or directory not yet installed }

  if (Name = 'Hoptern.exe') and RunningAtTarget(Path) then begin
    Reason := 'running';
    Result := Localized(
      'Please close Hoptern before installing'#13#10#13#10 +
      'Save your work and quit Hoptern. If it is still running after you close the window, right-click the Hoptern icon in the notification area and choose Quit. Then click Retry to continue.',
      '请关闭正在运行的 Hoptern'#13#10#13#10 +
      '请先保存工作并退出 Hoptern。如果关闭窗口后程序仍在运行，请右键单击任务栏通知区域中的 Hoptern 图标，选择“退出”。退出后，点击“重试”继续安装。');
  end else if (Error = 32) or (Error = 33) or (Error = 1224) then begin
    Reason := 'busy ' + Name;
    Result := Name + Localized(
      ' is in use. Close the application using it, then click Retry.',
      ' 正被占用。请关闭占用此文件的程序，然后点击“重试”。');
  end else begin
    Reason := 'check failed ' + Name;
    Result := Localized('Cannot check ', '无法检查 ') + Name +
      Localized('. Check permissions and click Retry.', '。请检查权限后点击“重试”。');
  end;
  Log('Hoptern preflight: ' + Reason + ' (Windows error ' + IntToStr(Error) + ')');
  if Reason <> 'running' then
    Result := Result + #13#10 + SysErrorMessage(Error);
end;

function TargetsReady: Boolean;
var
  Problem: String;
begin
  repeat
    Problem := CheckTarget('Hoptern.exe');
    if Problem = '' then Problem := CheckTarget('ghostty-vt.dll');
    Result := Problem = '';
    if Result or WizardSilent then Exit;
    { Native buttons follow Windows, including on Chinese desktops. }
  until MsgBox(Problem, mbError, MB_RETRYCANCEL) <> IDRETRY;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  { Returning an error here can show Inno's own message box on /SILENT
    without /SUPPRESSMSGBOXES. Abort at ssInstall, before Setup writes. }
  Blocked := not TargetsReady;
  Result := '';
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep = ssInstall then begin
    if Blocked then Abort;
    if not TargetsReady then Abort;
  end;
end;

procedure ExeInstalled;
begin
  ExeCopied := True;
end;

procedure DllInstalled;
begin
  DllCopied := True;
end;

procedure CheckPayload;
begin
  { An application can start between the last probe and the native copy.
    Verify both writes before proceeding to shortcuts and registration, even
    if the user selected Ignore in a native file error dialog. }
  try
    PayloadVerified := ExeCopied and DllCopied and
      (CompareText(GetSHA256OfFile(ExpandConstant('{app}\Hoptern.exe')),
        '{#GetSHA256OfFile(PayloadDir + "\Hoptern.exe")}') = 0) and
      (CompareText(GetSHA256OfFile(ExpandConstant('{app}\ghostty-vt.dll')),
        '{#GetSHA256OfFile(PayloadDir + "\ghostty-vt.dll")}') = 0);
  except
    PayloadVerified := False;
  end;
  if not PayloadVerified then begin
    Log('Hoptern installation failed: missing or mismatched payload');
    if not WizardSilent then
      MsgBox(Localized('Hoptern could not be updated. Close the application and run Setup again.',
        '无法更新 Hoptern。请退出程序后重新运行安装程序。'), mbError, MB_OK);
    Blocked := True;
    WizardForm.Close;
  end;
end;

procedure CancelButtonClick(CurPageID: Integer; var Cancel, Confirm: Boolean);
begin
  if Blocked then begin
    Cancel := True;
    Confirm := False;
  end;
end;

{ Even when cancellation is disabled, never report a skipped copy as success. }
function ShouldSkipPage(PageID: Integer): Boolean;
begin
  Result := (PageID = wpFinished) and not PayloadVerified;
end;

function GetCustomSetupExitCode: Integer;
begin
  if PayloadVerified then Result := 0 else Result := 4;
end;
