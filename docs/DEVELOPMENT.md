# Development

## Build

Run `bash scripts/build-linux.sh` on Linux amd64 or `.\scripts\build-windows.ps1` in PowerShell on Windows amd64. Both use Python 3, the root go.mod toolchain and mygo_noinspector. Linux needs GTK 4 at runtime. The Windows GUI executable uses ConPTY on Windows 11. Keep the whole `dist/` directory together. The build checks the plugin source revision, platform filename, URL and SHA-256 against the locked MyGo manifest. Update the runtime checks in `cmd/hoptern/platform_*.go` with the dependency. About and the status bar embed the root VERSION.

The two jobs in [ci.yml](../.github/workflows/ci.yml) build, verify, vet and race-test native candidates for PRs and main. Artifacts include third-party notices from the dependency modules, Go, [Ghostty](../assets/Ghostty-LICENSE) and [Lucide](../assets/icons/LICENSE). GitHub artifact extraction can require `chmod +x hoptern`. Cross-compilation does not validate native execution.

## Focused checks

For changes to application logic, use the relevant packages. A full check of the current application packages is available with a Go race detector toolchain and C compiler on the target OS. The Windows race detector needs a compatible MinGW-w64 C compiler.

```sh
go test -race -count=1 -tags mygo_noinspector ./cmd/hoptern ./internal/...
go vet -tags mygo_noinspector ./cmd/hoptern ./internal/...
```

Use isolated local fixtures and throwaway identities. For UI changes, inspect the affected interactions in the running application. Avoid image-difference tests for styling. Documentation-only changes need link and diff checks.

For the VT integration cases, build first and set `MYGO_GHOSTTY_VT="$PWD/dist/libghostty-vt.so"` to the verified library. In PowerShell use `$env:MYGO_GHOSTTY_VT = (Resolve-Path dist/ghostty-vt.dll).Path`. Keep TEMP on the checkout drive for the Windows loopback POSIX fixture. Windows tests use a random local Agent pipe and in-memory identities. `HOPTERN_TEST_KEYRING=1` on Windows adds creation, retrieval and deletion of randomly named synthetic credentials. On Linux set `HOPTERN_TEST_KEYRING=1` to include the private D-Bus and GNOME Keyring fixtures. The tests create their own bus, isolated home, temporary Agent and loopback keys. They require dbus-daemon, gnome-keyring-daemon, ssh-agent and ssh-add. Keep any desktop smoke test on a temporary home and configuration.

## Local data

| Purpose | Linux (XDG base with default) | Windows |
| --- | --- | --- |
| Profiles, preferences and trust | `$XDG_CONFIG_HOME/hoptern` or `~/.config/hoptern` | `%APPDATA%\Hoptern` |
| Transfer manifests and places | `$XDG_DATA_HOME/hoptern` or `~/.local/share/hoptern` | `%LOCALAPPDATA%\Hoptern` |
| Cache | `$XDG_CACHE_HOME/hoptern` or `~/.cache/hoptern` | `%LOCALAPPDATA%\Hoptern\Cache` |

The first launch copies legacy transfers and missing places from the configuration root under exclusive locks. Both original manifests remain there. Once present, the data directory's transfers folder is authoritative. An unreadable store stops startup. Back up both roots together. Re-select unavailable shell, starting directory and key paths before use. Credentials remain in the original OS vault. The profile retains the bound reference, never the secret. Use session input if needed. Linux uses Secret Service via godbus/dbus/v5. Windows uses non-roaming generic credentials in the current user's Credential Manager and the local OpenSSH Agent pipe. Avoid logging profiles, terminal content and credentials.

## File tests and storage

The data lock protects `transfers/tasks.json`, its recovery copy and per-profile `places-*.json` files. These contain private paths and connection metadata. Keep them out of version control and reports. Transfer payloads stay on the source and destination filesystems. Linux uses openat2 and renameat2. Windows uses native file handles and reparse checks. Windows local permission changes only affect the read-only attribute. SFTP uses github.com/pkg/sftp v1.13.9 (BSD-2-Clause) and github.com/kr/fs v0.1.0 (BSD-3-Clause). Include their license notices with packaged binaries.

Run the loopback interruption and restart checks with the normal build tag. The file tab test needs the verified terminal library. The server-side copy tests use a local OpenSSH sftp-server executable when installed.

```sh
MYGO_GHOSTTY_VT="$PWD/dist/libghostty-vt.so" go test -race -count=1 -tags mygo_noinspector -v -run 'Test(FileTraffic|FileResume|FileTabLifetime|DisconnectFileTasks|ServerSideCopy)' ./cmd/hoptern
```

TestFileTraffic counts SFTP DATA and WRITE bytes separately from the private marker. Its 2 MiB fixture expects one payload pass. The acceptance digest and explicit SHA-256 comparison run outside that interval. TestFileResume checks transport loss, clean shutdown and crash recovery in both directions, including the first resumed write and a single destination publication.

## Windows 11 first launch

1. Use an isolated test account and fresh application directories. Extract the matching x64 artifact, compare `Get-FileHash` results with SHA256SUMS and launch from another working directory. Check the bundled DLL loads and About matches VERSION.
2. Switch languages and type Chinese text in the editor and a local terminal. Check composition and selection. Open two ConPTY tabs, resize one, start a child process, close that tab and check the other remains usable.
3. Connect to a disposable loopback SSH/SFTP fixture. Verify the host fingerprint, try session-only input and exercise all three forwarding modes on loopback. Stop them and disconnect.
4. Browse a drive and a controlled UNC share, transfer Chinese filenames, resolve a case collision and verify a paused transfer survives restart. Verify a second process cannot open the same configuration.
5. Check 100%, 125% and 150% display scaling, app zoom, theme and keyboard shortcuts while retaining a live tab. Inspect the compact mapping editor manually.

## Repository hygiene

Keep only maintained source, tests, reusable build tools, licensed assets and current documentation under version control. Unit tests live beside their Go packages. Put generated outputs in `dist/` and transient run evidence or milestone notes in `.build/`. Keep receipts and review transcripts in the local development session. Add new packages, packaging files or workflows only with their first working use.

For historical context, inspect the tree at [ec837914](https://github.com/jacketzc/Hoptern/tree/ec83791462040de605e9a4d3cf82548d19b92eff). Use `git show ec837914:M1-REPORT.md` or `git ls-tree -r ec837914 -- T0-R1 artifacts` from a clone with that history. These records are not required for a build.

## File interaction checks

Run the file and editor integration tests with the verified VT library and the normal race checks. `TestMoveTraffic` checks zero payload reads with both extensions on Linux and OpenSSH, four reads with only hard links and zero reads on the standard rename path. Test the same-byte source swap, competing Save As destination, lost link acknowledgement and queue rename after restart. Check that a native drag offers only a completed download and refuses changed files. `TestRelocateDownloadRestart` checks both real directories after restart. The editor tests use disposable loopback SSH servers and temporary files. MyGo event tests cover filtering, drop destinations, delayed completion and keyboard focus.

Manual desktop checks require a disposable profile and temporary data roots on each platform. Open a text copy with the system association and a chosen editor, save twice while a transfer runs and recover a pending copy after restart. Test actual file manager drops into filtered subfolders and reveal completed downloads. Drag a completed file from Transfers into another folder, verify its contents and confirm that the original local download remains. Repeat with cancellation and with a replaced local file. On Windows also check This PC, known folders, removable drives and a controlled UNC share. A simulated drag or a cross-build does not cover the native desktop.

## Desktop preferences and recovery checks

Use a temporary home and a disposable configuration and data directory. The standard race suite covers backup references and rejected writes, live concurrency reductions, a private D-Bus tray watcher on Linux and exit immediately after an editor save. To repeat these checks locally, run the following after building.

```sh
MYGO_GHOSTTY_VT="$PWD/dist/libghostty-vt.so" go test -race -count=1 -tags mygo_noinspector -run 'Test(Backup|Experience|PreferencePages|LegacyManifest|LowerConcurrency|Tray|Window|QuitWithFreshEditorSave|ManualSessionLogging|PrivateApplicationLog)' ./cmd/hoptern ./internal/profile ./internal/transfer
```

On each real desktop, verify the native backup picker, tab labels, keyboard focus, hidden files, file associations and notification delivery. Check maximization, sidebar toggling and both splitters through a restart with a monitor removed. On Windows test the notification area and its overflow menu. On Linux test with and without a StatusNotifier host. Hide during a loopback transfer, restore via each tray action and remove the host while hidden. Verify that Quit shows the summary, Cancel keeps traffic running and a confirmed exit leaves a paused task and an unmonitored edit copy. Record synthetic terminal output in just one of two tabs and verify the status indicator and stop control.
