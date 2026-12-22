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
Source: "{#PayloadDir}\Hoptern.exe"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PayloadDir}\ghostty-vt.dll"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PayloadDir}\LICENSES.txt"; DestDir: "{app}"; Flags: ignoreversion
Source: "{#PayloadDir}\SHA256SUMS"; DestDir: "{app}"; Flags: ignoreversion

[Icons]
Name: "{userprograms}\Hoptern"; Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"
Name: "{userdesktop}\Hoptern"; Filename: "{app}\Hoptern.exe"; WorkingDir: "{app}"; Tasks: desktopicon
