#Requires -Version 7.4
param([Parameter(Mandatory)][string]$Packages)

$ErrorActionPreference = 'Stop'
# Inno also writes HKCU and Start Menu entries. Never use a developer account.
if (!$IsWindows -or $env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted') {
    throw 'This test requires a fresh GitHub-hosted Windows runner'
}
$key = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\jacketzc.Hoptern_is1'
$shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'Hoptern.lnk'
$desktop = Join-Path ([Environment]::GetFolderPath('DesktopDirectory')) 'Hoptern.lnk'
if ((Test-Path $key) -or (Test-Path $shortcut) -or (Test-Path $desktop) -or
    (Test-Path "$env:LOCALAPPDATA\Programs\Hoptern")) {
    throw 'Refusing to touch a previous Hoptern installation'
}

$version = (Get-Content VERSION -Raw).Trim()
$setup = (Resolve-Path "$Packages/Hoptern-$version-x64-Setup.exe").Path
$archive = (Resolve-Path "$Packages/Hoptern-$version-windows-x64.zip").Path
# Inno writes the text into a space-padded version resource.
$info = [Diagnostics.FileVersionInfo]::GetVersionInfo($setup)
$numeric = $info.ProductMajorPart, $info.ProductMinorPart, $info.ProductBuildPart, $info.ProductPrivatePart -join '.'
$expected = python -c 'from scripts.release import versions; import sys; print(versions(sys.argv[1])[1])' $version
if ($LASTEXITCODE -ne 0 -or $info.ProductVersion.TrimEnd(' ') -cne $version -or $numeric -cne $expected) {
    throw "Expected $version ($expected), found '$($info.ProductVersion)' ($numeric)"
}
$root = (New-Item -ItemType Directory -Path (Join-Path $env:RUNNER_TEMP ([guid]::NewGuid()))).FullName
$portable = Join-Path $root 'Portable'
$installed = Join-Path $root 'Installed Hoptern'
$stores = @{ APPDATA = "$root\Roaming"; LOCALAPPDATA = "$root\Local" }

Add-Type -Name IconCheck -Namespace HopternSmoke -MemberDefinition @'
[System.Runtime.InteropServices.DllImport("user32.dll", EntryPoint = "GetClassLongPtrW")]
public static extern System.IntPtr GetClassLongPtr(System.IntPtr hwnd, int index);
'@

function Test-HopternLaunch([string]$Directory) {
    foreach ($name in 'SHA256SUMS', 'Hoptern.exe', 'ghostty-vt.dll', 'LICENSES.txt') {
        if ((Get-FileHash "$Directory/$name").Hash -ne (Get-FileHash "dist/$name").Hash) {
            throw "Unexpected packaged bytes for $name"
        }
    }
    $homeDir = (New-Item -ItemType Directory -Path (Join-Path $root ([guid]::NewGuid()))).FullName
    $environment = @{
        USERPROFILE = $homeDir
        APPDATA = "$homeDir\Roaming"
        LOCALAPPDATA = "$homeDir\Local"
        MYGO_GHOSTTY_VT = $null
    }
    $app = Start-Process "$Directory\Hoptern.exe" -WorkingDirectory $homeDir -Environment $environment -PassThru
    try {
        $deadline = [DateTime]::UtcNow.AddSeconds(30)
        do {
            Start-Sleep -Milliseconds 250
            $app.Refresh()
            if ($app.HasExited -or [DateTime]::UtcNow -gt $deadline) { throw 'Hoptern startup failed' }
        } until ($app.MainWindowHandle -ne 0 -and $app.Responding)
        # MyGo registers both GCLP_HICON and GCLP_HICONSM from resource 1.
        foreach ($index in -14, -34) {
            if ([HopternSmoke.IconCheck]::GetClassLongPtr($app.MainWindowHandle, $index) -eq [IntPtr]::Zero) {
                throw "Missing Hoptern window class icon ($index)"
            }
        }
        if ($app.Modules.FileName -notcontains "$Directory\ghostty-vt.dll" -or
            !(Test-Path "$homeDir\Local\Hoptern\Cache") -or !(Test-Path "$homeDir\Roaming\Hoptern")) {
            throw 'Hoptern did not use the bundled DLL and isolated user stores'
        }
        if (!$app.CloseMainWindow() -or !$app.WaitForExit(15000) -or $app.ExitCode -ne 0) {
            throw 'Hoptern failed to exit cleanly'
        }
    } finally {
        if (!$app.HasExited) { $app.Kill() }
        $app.Dispose()
    }
}

function Invoke-HopternInstaller([string]$Path, [string]$Options) {
    $arguments = "/VERYSILENT /NORESTART /SUPPRESSMSGBOXES $Options"
    $process = Start-Process $Path -ArgumentList $arguments -WorkingDirectory $root -Environment $stores -Wait -PassThru
    if ($process.ExitCode -ne 0) { throw "Installer failed with code $($process.ExitCode)" }
}

function Test-HopternData([string]$Action) {
    go run -tags mygo_noinspector scripts/smoke_data.go $Action "$($stores.APPDATA)\Hoptern" "$($stores.LOCALAPPDATA)\Hoptern"
    if ($LASTEXITCODE -ne 0) { throw "User data $Action failed" }
}

Expand-Archive -LiteralPath $archive -DestinationPath $portable
Test-HopternLaunch $portable
# Exercise a version change with the same app bytes and a disposable installer.
$fixture = Join-Path $root 'fixture.exe'
python -c @'
import sys
from pathlib import Path
from scripts.package_windows import compile_installer
compile_installer(Path("dist").resolve(), Path(sys.argv[1]), "0.0.0-smoke", "0.0.0.0")
'@ $fixture
if ($LASTEXITCODE -ne 0) { throw 'Installer fixture build failed' }

Invoke-HopternInstaller $fixture "/DIR=`"$installed`""
if ((Get-ItemProperty $key).DisplayVersion -ne '0.0.0-smoke') { throw 'Fixture registration failed' }
Test-HopternData seed
if (Test-Path $desktop) { throw 'Unexpected desktop shortcut by default' }
Invoke-HopternInstaller $setup '/TASKS=desktopicon'
$entry = Get-ItemProperty $key
if ($entry.DisplayVersion -cne $version -or $entry.InstallLocation.TrimEnd('\') -ne $installed -or
    !(Test-Path $shortcut) -or !(Test-Path $desktop)) {
    throw 'Incorrect upgrade registration or shortcuts'
}
$shell = New-Object -ComObject WScript.Shell
foreach ($link in $shortcut, $desktop) {
    if ($shell.CreateShortcut($link).TargetPath -ne "$installed\Hoptern.exe") {
        throw "Shortcut does not target the icon-bearing executable: $link"
    }
}
Test-HopternData check
Test-HopternLaunch $installed
Invoke-HopternInstaller "$installed\unins000.exe" ''
if ((Test-Path $key) -or (Test-Path $shortcut) -or (Test-Path $desktop) -or (Test-Path "$installed\Hoptern.exe") -or
    (Test-Path "$installed\ghostty-vt.dll")) { throw 'Incomplete uninstall' }
Test-HopternData check
