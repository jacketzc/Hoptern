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
SetupLogging=yes
WizardStyle=modern
Compression=lzma2
SolidCompression=yes

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
; Publish the two images together at ssInstall, outside Inno's skippable copy dialogs.
Source: "{#PayloadDir}\Hoptern.exe"; Flags: dontcopy
Source: "{#PayloadDir}\ghostty-vt.dll"; Flags: dontcopy
Source: "{#PayloadDir}\LICENSES.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PayloadDir}\hoptern.package"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PayloadDir}\SHA256SUMS"; DestDir: "{app}"; Flags: ignoreversion

[UninstallDelete]
Type: files; Name: "{app}\Hoptern.exe"
Type: files; Name: "{app}\ghostty-vt.dll"
Type: dirifempty; Name: "{app}"; Check: CreatedAppDir

[Icons]
Name: "{userprograms}\Hoptern"; Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"
Name: "{userdesktop}\Hoptern"; Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"; Tasks: desktopicon

[Run]
Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"; Description: "{code:LaunchDescription}"; Flags: postinstall nowait skipifsilent

[Code]
type
  TImageFile = record
    Name, Path, Backup: String;
    Original, Staged: THandle;
    Saved: Boolean;
  end;
  { FILE_RENAME_INFO for the 32-bit Inno 6 process, including x64 install mode. }
  TRenameInfo = record
    Flags, RootDirectory, NameBytes: DWORD;
    FileName: array[0..1023] of Word;
  end;

var
  AppImage, LibraryImage: TImageFile;
  Blocked, CreatedDir: Boolean;

function GetUserDefaultUILanguage: Word;
  external 'GetUserDefaultUILanguage@kernel32.dll stdcall';
function OpenTarget(Name: String; Access, Share, Security, Creation, Flags, Template: DWORD): THandle;
  external 'CreateFileW@kernel32.dll stdcall';
function CloseTarget(Handle: THandle): Boolean;
  external 'CloseHandle@kernel32.dll stdcall';
function SetRenameInfo(Handle: THandle; Kind: DWORD; var Info: TRenameInfo; Size: DWORD): Boolean;
  external 'SetFileInformationByHandle@kernel32.dll stdcall';
function SetDisposition(Handle: THandle; Kind: DWORD; var Discard: Byte; Size: DWORD): Boolean;
  external 'SetFileInformationByHandle@kernel32.dll stdcall';
function FlushTarget(Handle: THandle): Boolean;
  external 'FlushFileBuffers@kernel32.dll stdcall';

function CreatedAppDir: Boolean;
begin
  Result := CreatedDir;
end;

function Localized(English, Chinese: String): String;
begin
  { The wizard only ships Default.isl. Use the Windows UI language directly. }
  if (GetUserDefaultUILanguage and $3FF) = 4 then
    Result := Chinese
  else
    Result := English;
end;

function LaunchDescription(Param: String): String;
begin
  Result := Localized('Launch Hoptern', '启动 Hoptern');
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

function LockTarget(var Image: TImageFile): String;
var
  Name, Path, Reason: String;
  Handle: THandle;
  Error: DWORD;
begin
  Result := '';
  Name := Image.Name;
  Path := Image.Path;
  if FileExists(Path + '.hoptern-rollback') then begin
    Log('Hoptern recovery file exists: ' + Path + '.hoptern-rollback');
    Result := Localized(
      'Check the previous Setup log and resolve this recovery file before retrying:',
      '请查看上次安装日志，处理以下恢复文件后重试：') + #13#10 + Path + '.hoptern-rollback';
    Exit;
  end;
  { GENERIC_WRITE | DELETE, no sharing, OPEN_EXISTING. A mapped image denies write
    access even when the loader has already closed its original file handle. }
  Handle := OpenTarget(Path, $40010000, 0, 0, 3, $00200000, 0); { OPEN_REPARSE_POINT }
  if Handle <> THandle(-1) then begin
    Image.Original := Handle;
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

procedure ReleaseHandle(var Handle: THandle; Discard: Boolean);
var
  DeleteOnClose: Byte;
begin
  if Handle = 0 then Exit;
  { FileDispositionInfo deletes only the object we actually hold. }
  DeleteOnClose := 1;
  if Discard then
    if not SetDisposition(Handle, 4, DeleteOnClose, 1) then
      Log('Hoptern cleanup failed: ' + SysErrorMessage(DLLGetLastError));
  CloseTarget(Handle);
  Handle := 0;
end;

function TargetsReady: Boolean;
var
  Problem: String;
begin
  repeat
    Problem := LockTarget(AppImage);
    if Problem = '' then Problem := LockTarget(LibraryImage);
    Result := Problem = '';
    if Result then Exit;
    ReleaseHandle(AppImage.Original, False);
    ReleaseHandle(LibraryImage.Original, False);
    if WizardSilent then Exit;
    { Native buttons follow Windows, including on Chinese desktops. }
  until MsgBox(Problem, mbError, MB_RETRYCANCEL) <> IDRETRY;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
begin
  { Returning an error here can show Inno's own message box on /SILENT
    without /SUPPRESSMSGBOXES. Abort at ssInstall, before Setup writes. }
  AppImage.Name := 'Hoptern.exe';
  LibraryImage.Name := 'ghostty-vt.dll';
  AppImage.Path := ExpandConstant('{app}\') + AppImage.Name;
  LibraryImage.Path := ExpandConstant('{app}\') + LibraryImage.Name;
  Blocked := not TargetsReady;
  ReleaseHandle(AppImage.Original, False);
  ReleaseHandle(LibraryImage.Original, False);
  Result := '';
end;

procedure StageImage(var Image: TImageFile);
var
  Source: TFileStream;
  Dest: THandleStream;
  Buffer: AnsiString;
  Count: Integer;
  Handle: THandle;
  Prefix: String;
begin
  { Stage beside the destination. CREATE_NEW never overwrites a stale file. }
  Prefix := Image.Path + '.' + ExtractFileName(ExpandConstant('{tmp}'));
  { A pending recovery also blocks moving a competing file aside on a rerun.
    RenameLocked never replaces an existing backup. }
  Image.Backup := Image.Path + '.hoptern-rollback';
  Handle := OpenTarget(Prefix, $40010000, 0, 0, 1, 0, 0);
  if Handle = THandle(-1) then RaiseException(SysErrorMessage(DLLGetLastError));
  Image.Staged := Handle;
  Dest := THandleStream.Create(Handle);
  try
    Source := TFileStream.Create(ExpandConstant('{tmp}\') + Image.Name, fmOpenRead or fmShareDenyWrite);
    try
      { ReadBuffer and WriteBuffer fail on short I/O, including on Inno 6.3. }
      SetLength(Buffer, 65536);
      while Source.Position < Source.Size do begin
        Count := Source.Size - Source.Position;
        if Count > Length(Buffer) then Count := Length(Buffer);
        Source.ReadBuffer(Buffer, Count);
        Dest.WriteBuffer(Buffer, Count);
      end;
      if (Dest.Size <> Source.Size) or not FlushTarget(Handle) then
        RaiseException('Could not flush ' + Image.Name);
    finally
      Source.Free;
    end;
  finally
    Dest.Free; { THandleStream does not own the handle }
  end;
end;

function RenameLocked(Handle: THandle; Path: String): Boolean;
var
  Info: TRenameInfo;
  I: Integer;
begin
  { No replace. A new occupant of an absent name must win the race. }
  if Length(Path) >= 1024 then RaiseException('Installation path too long');
  Info.Flags := 0;
  Info.RootDirectory := 0;
  Info.NameBytes := Length(Path) * 2;
  for I := 1 to Length(Path) do Info.FileName[I - 1] := Ord(Path[I]);
  Info.FileName[Length(Path)] := 0;
  Result := SetRenameInfo(Handle, 3, Info, 12 + Info.NameBytes + 2);
end;

procedure PublishImage(var Image: TImageFile);
begin
  if Image.Original <> 0 then begin
    if not RenameLocked(Image.Original, Image.Backup) then
      RaiseException(SysErrorMessage(DLLGetLastError));
    Image.Saved := True;
  end;
  if not RenameLocked(Image.Staged, Image.Path) then
    RaiseException(SysErrorMessage(DLLGetLastError));
end;

procedure FinishImage(var Image: TImageFile; Commit: Boolean; var Recovery: String);
begin
  ReleaseHandle(Image.Staged, not Commit);
  if Image.Saved and not Commit then
    if not RenameLocked(Image.Original, Image.Path) then
      Recovery := Recovery + #13#10#13#10 + Image.Backup + #13#10 + ' -> ' + Image.Path;
  ReleaseHandle(Image.Original, Commit and Image.Saved);
  Image.Saved := False;
end;

function FinishImages(Commit: Boolean): Boolean;
var
  Recovery: String;
begin
  { Release the executable last, after the DLL is in its final state. }
  Recovery := '';
  FinishImage(LibraryImage, Commit, Recovery);
  FinishImage(AppImage, Commit, Recovery);
  if CreatedDir and not Commit then RemoveDir(ExpandConstant('{app}'));
  CreatedDir := False;
  Result := Recovery = '';
  if not Result then begin
    Recovery := Localized(
      'Do not start Hoptern or rerun Setup until you restore the original files. ' +
      'Check each destination and move any conflicting file to a safe place. ' +
      'Then rename each saved original to the path shown after the arrow.',
      '恢复原文件前，请勿启动 Hoptern 或重新运行安装程序。请检查每个目标路径，将冲突文件移至安全位置，再将保留的原文件重命名为箭头后的路径。') + Recovery;
    Log('Hoptern recovery required: ' + Recovery);
    if not WizardSilent then MsgBox(Recovery, mbError, MB_OK);
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
var
  AppDir: String;
begin
  if CurStep = ssInstall then begin
    if Blocked then Abort;
    try
      ExtractTemporaryFile(AppImage.Name);
      ExtractTemporaryFile(LibraryImage.Name);
      AppDir := ExpandConstant('{app}');
      if not DirExists(AppDir) then begin
        { Only a successful creation of the leaf grants cleanup ownership. }
        if not ForceDirectories(ExtractFileDir(AppDir)) then
          RaiseException('Cannot create parent directory');
        CreatedDir := CreateDir(AppDir);
        if not CreatedDir then RaiseException('Cannot create application directory');
      end;
      { Any lock acquired after preparation is now detected before either
        original moves. Hold both old and new files through registration. }
      Blocked := not TargetsReady;
      if not Blocked then begin
        StageImage(AppImage);
        StageImage(LibraryImage);
        PublishImage(AppImage);
        PublishImage(LibraryImage);
      end;
    except
      Log('Hoptern payload failed: ' + GetExceptionMessage);
      Blocked := True;
      if FinishImages(False) and not WizardSilent then
        MsgBox(Localized('Hoptern could not be updated. Check the setup log and run Setup again.',
          '无法更新 Hoptern。请检查安装日志后重新运行安装程序。'), mbError, MB_OK);
    end;
    if Blocked then Abort;
  end else if CurStep = ssPostInstall then
    FinishImages(True);
end;

procedure DeinitializeSetup;
begin
  { Also restore the pair if Setup is cancelled before ssPostInstall. }
  FinishImages(False);
end;
