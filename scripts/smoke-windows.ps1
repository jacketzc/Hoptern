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
$payload = Join-Path $root 'Installed payload'
$stores = @{ APPDATA = "$root\Roaming"; LOCALAPPDATA = "$root\Local" }

Add-Type -Name IconCheck -Namespace HopternSmoke -MemberDefinition @'
[System.Runtime.InteropServices.DllImport("user32.dll", EntryPoint = "GetClassLongPtrW")]
public static extern System.IntPtr GetClassLongPtr(System.IntPtr hwnd, int index);
'@

function Test-HopternLaunch([string]$Directory, [scriptblock]$WhileRunning) {
    $source = if ($Directory -eq $portable) { 'dist' } else { $payload }
    $kind = if ($Directory -eq $portable) { 'portable' } else { 'installed' }
    if ((Get-Content "$Directory/hoptern.package" -Raw).Trim() -cne $kind) { throw 'Bad package marker' }
    foreach ($name in 'SHA256SUMS', 'Hoptern.exe', 'ghostty-vt.dll', 'LICENSES.txt', 'hoptern.package') {
        if ((Get-FileHash "$Directory/$name").Hash -ne (Get-FileHash "$source/$name").Hash) {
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
    # CloseMainWindow must exit even when the runner has a working tray.
    $config = Join-Path $environment.APPDATA 'Hoptern'
    New-Item -ItemType Directory -Path $config -Force | Out-Null
    $dataDir = Join-Path $environment.LOCALAPPDATA 'Hoptern'
    New-Item -ItemType Directory -Path $dataDir -Force | Out-Null
    Set-Content -LiteralPath "$dataDir\updates.json" -Encoding utf8NoBOM -Value '{"automatic":false}'
    Set-Content -LiteralPath "$config\profiles.json" -Encoding utf8NoBOM -Value '{"Version":2,"Settings":{"Zoom":100,"Points":12,"Tray":true,"HideOnClose":false}}'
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
            !(Test-Path "$homeDir\Local\Hoptern\Cache") -or !(Test-Path -LiteralPath "$config\lock")) {
            throw 'Hoptern did not use the bundled DLL and isolated user stores'
        }
        if ($WhileRunning) {
            & $WhileRunning $app
            if ($app.HasExited) { throw 'Setup closed the running application' }
        }
        if (!$app.CloseMainWindow() -or !$app.WaitForExit(15000) -or $app.ExitCode -ne 0) {
            throw 'Hoptern failed to exit cleanly'
        }
    } finally {
        if (!$app.HasExited) { $app.Kill() }
        $app.Dispose()
    }
}

function Invoke-HopternInstaller([string]$Path, [string]$Options, [string]$Mode, [string[]]$BlockedBy) {
    # Exercise default logging, including when Setup cannot restore a file.
    $tempDir = (New-Item -ItemType Directory -Path (Join-Path $root ([guid]::NewGuid()))).FullName
    $environment = $stores + @{ TEMP = $tempDir; TMP = $tempDir }
    $arguments = "$Mode /NORESTART $Options"
    $process = Start-Process $Path -ArgumentList $arguments -WorkingDirectory $root -Environment $environment -PassThru
    try {
        $timeout = if ($BlockedBy) { 30000 } else { 120000 }
        if (!$process.WaitForExit($timeout)) {
            $process.Kill($true)
            throw "Setup timed out in $Mode"
        }
        if ($BlockedBy) {
            Write-Host "Setup $Mode ($BlockedBy) exited with code $($process.ExitCode)"
            $logs = @(Get-ChildItem -LiteralPath $tempDir -File -Filter '*.txt')
            if ($process.ExitCode -eq 0 -or $logs.Count -ne 1) { throw "Expected $Mode failure and one log" }
            foreach ($message in $BlockedBy) {
                if (!(Select-String -LiteralPath $logs[0].FullName -SimpleMatch $message -Quiet)) {
                    throw "Missing $Mode diagnostic for $message"
                }
            }
        } elseif ($process.ExitCode -ne 0) {
            throw "Setup $Mode failed with code $($process.ExitCode)"
        }
    } finally {
        $process.Dispose()
    }
}

function Test-BlockedUpgrade([string[]]$Reason, [Diagnostics.Process]$RunningApp, [string]$Fault) {
    $files = 'Hoptern.exe', 'ghostty-vt.dll', 'LICENSES.txt', 'SHA256SUMS', 'hoptern.package'
    $before = @{}
    foreach ($name in $files) {
        $before[$name] = (Get-Item -LiteralPath "$installed\$name").LastWriteTimeUtc
    }
    $entries = @(Get-ChildItem -LiteralPath $installed -Force -Name)
    foreach ($mode in '/SILENT', '/VERYSILENT') {
        if ($Fault) {
            $options = "/TASKS=desktopicon /NOCANCEL /Fault=$Fault"
            # Suppress only the intentional native [Dirs] error after publication.
            if ($Fault -eq 'after') { $options += ' /SUPPRESSMSGBOXES' }
            Invoke-HopternInstaller $faultSetup $options $mode $Reason
        } else {
            Invoke-HopternInstaller $setup '/TASKS=desktopicon' $mode $Reason
        }
        if ($RunningApp -and $RunningApp.HasExited) { throw "Setup $mode stopped Hoptern" }
        if ($Fault -eq 'collision') {
            $target = "$installed\ghostty-vt.dll"
            $saved = "$target.hoptern-rollback"
            if ([IO.File]::ReadAllText($target) -cne 'smoke competitor' -or
                (Get-FileHash $saved).Hash -ne (Get-FileHash 'dist\ghostty-vt.dll').Hash) {
                throw "Blocked $mode upgrade lost the competing DLL or the original"
            }
            # Rehearse the logged recovery with non-replacing moves inside the fixture.
            [IO.File]::Move($target, (Join-Path $root ([guid]::NewGuid())))
            [IO.File]::Move($saved, $target)
        }
        if (Compare-Object $entries @(Get-ChildItem -LiteralPath $installed -Force -Name)) {
            throw "Blocked $mode upgrade left unexpected files"
        }
        foreach ($name in $files) {
            if ((Get-FileHash "$installed\$name").Hash -ne (Get-FileHash "$payload\$name").Hash -or
                (Get-Item -LiteralPath "$installed\$name").LastWriteTimeUtc -ne $before[$name]) {
                throw "Blocked $mode upgrade modified $name"
            }
        }
        $entry = Get-ItemProperty $key
        if ($entry.DisplayVersion -cne '0.0.0-smoke' -or $entry.InstallLocation.TrimEnd('\') -ne $installed -or
            !(Test-Path $shortcut) -or (Test-Path $desktop)) {
            throw "Blocked $mode upgrade changed registration or shortcuts"
        }
    }
}

function Test-HopternData([string]$Action) {
    go run -tags mygo_noinspector scripts/smoke_data.go $Action "$($stores.APPDATA)\Hoptern" "$($stores.LOCALAPPDATA)\Hoptern"
    if ($LASTEXITCODE -ne 0) { throw "User data $Action failed" }
}

Expand-Archive -LiteralPath $archive -DestinationPath $portable
# Older registration metadata only. A real 0.1.0 upgrade needs a disposable desktop.
$fixture = Join-Path $root 'fixture.exe'
$faultSetup = Join-Path $root 'faults.exe'
python -c @'
import sys
from pathlib import Path
sys.path.insert(0, "scripts")
from package_windows import compile_installer
from test_windows_installer import compile_failure_fixture
from release import payload
installed = Path(sys.argv[5])
payload(Path("dist").resolve(), installed, "windows", "installed")
compile_installer(installed, Path(sys.argv[1]), "0.0.0-smoke", "0.0.0.0")
compile_failure_fixture(installed, Path(sys.argv[2]), sys.argv[3], sys.argv[4])
'@ $fixture $faultSetup $version $expected $payload
if ($LASTEXITCODE -ne 0) { throw 'Installer fixture build failed' }

New-Item -ItemType Directory -Path $installed | Out-Null
Test-HopternLaunch $portable {
    Invoke-HopternInstaller $fixture "/DIR=`"$installed`"" '/VERYSILENT'
}
if ((Get-ItemProperty $key).DisplayVersion -ne '0.0.0-smoke') { throw 'Fixture registration failed' }
Test-HopternData seed
if (Test-Path $desktop) { throw 'Unexpected desktop shortcut by default' }
# A rewrite from the same dist would normally preserve both bytes and timestamps.
foreach ($name in 'Hoptern.exe', 'ghostty-vt.dll', 'LICENSES.txt', 'SHA256SUMS', 'hoptern.package') {
    [IO.File]::SetLastWriteTimeUtc("$installed\$name", [DateTime]::UnixEpoch.AddYears(40))
}
Test-HopternLaunch $installed {
    param($RunningApp)
    Test-BlockedUpgrade 'Hoptern preflight: running' $RunningApp
}
$dll = [IO.File]::Open("$installed\ghostty-vt.dll", 'Open', 'Read', 'Read')
try {
    Test-BlockedUpgrade 'Hoptern preflight: busy ghostty-vt.dll'
} finally {
    $dll.Dispose()
}
Test-BlockedUpgrade 'Hoptern preflight: busy Hoptern.exe' -Fault exe
Test-BlockedUpgrade 'Hoptern preflight: busy ghostty-vt.dll' -Fault dll
Test-BlockedUpgrade @('Hoptern recovery required', "$installed\ghostty-vt.dll.hoptern-rollback",
    " -> $installed\ghostty-vt.dll") -Fault collision
Test-BlockedUpgrade 'smoke rollback after publication' -Fault after
Test-HopternData check
Test-HopternLaunch $portable {
    Invoke-HopternInstaller $setup '' '/SILENT'
}
if ((Get-ItemProperty $key).DisplayVersion -cne $version) { throw 'Silent upgrade failed' }
# Give /VERYSILENT an actual metadata upgrade as well as the initial install.
Invoke-HopternInstaller $fixture '' '/VERYSILENT'
if ((Get-ItemProperty $key).DisplayVersion -cne '0.0.0-smoke') { throw 'Fixture reset failed' }
Invoke-HopternInstaller $setup '/TASKS=desktopicon' '/VERYSILENT'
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
$uninstall = Start-Process "$installed\unins000.exe" -ArgumentList '/VERYSILENT /NORESTART /SUPPRESSMSGBOXES' `
    -WorkingDirectory $root -Environment $stores -Wait -PassThru
if ($uninstall.ExitCode -ne 0) { throw "Uninstaller failed with code $($uninstall.ExitCode)" }
if (!(Test-Path -LiteralPath $installed -PathType Container)) { throw 'Uninstall removed a pre-existing directory' }
if ((Test-Path $key) -or (Test-Path $shortcut) -or (Test-Path $desktop) -or (Test-Path "$installed\Hoptern.exe") -or
    (Test-Path "$installed\ghostty-vt.dll") -or (Test-Path "$installed\hoptern.package") -or
    (Test-Path "$installed\SHA256SUMS")) { throw 'Incomplete uninstall' }
Test-HopternData check
