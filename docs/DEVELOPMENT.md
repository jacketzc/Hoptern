# Development

## Build

Use Go 1.27.5 from the root module, Python 3.10+ and a native amd64 toolchain. The first build needs network access to uncached dependencies. Run `bash scripts/build-linux.sh` on Linux or `.\scripts\build-windows.ps1` in PowerShell on Windows. Both build with `mygo_noinspector`. About and the status bar embed [VERSION](../VERSION). Keep all five files in `dist/` together. The build checks the plugin source revision, platform filename, URL and SHA-256 against the locked MyGo manifest. Update the matching runtime checks in `cmd/hoptern/platform_*.go` with the dependency.

The internal `dist/SHA256SUMS` covers the executable, the adjacent VT library, `hoptern.package` and `LICENSES.txt`. The notices include Go, the dependency modules, [Ghostty](../assets/Ghostty-LICENSE) and [Lucide](../assets/icons/LICENSE). Hoptern has no separate project license declaration. The raw `Hoptern-linux-amd64` CI artifact may need `chmod +x hoptern` after extraction. Use the tarball to preserve the executable bit.

### Native packages

- On Ubuntu amd64 with GNU tar and dpkg-deb, run `bash scripts/build-linux.sh --package`. Both Ubuntu 24.04 and 26.04 use the same files in `artifacts/linux/`. GTK 4.14+ is required at runtime. The desktop entry calls `/usr/bin/hoptern`, a link into `/usr/lib/hoptern/`.
- On Windows x64 with MinGW-w64 (including `windres` on PATH) and Inno Setup 6.3+ on PATH or in its standard Program Files (x86) directory, run `.\scripts\build-windows.ps1 --package`. Find the ZIP and installer in `artifacts/windows/`. Keep `AppId=jacketzc.Hoptern` stable. The default install directory is `%LOCALAPPDATA%\Programs\Hoptern`. Runtime testing targets Windows 11 with ConPTY.
- The Windows build embeds [hoptern.ico](../assets/brand/hoptern.ico) as icon group 1 for MyGo and Explorer. Inno Setup uses the same icon. To refresh it after editing the brand SVG, run `inkscape assets/brand/hoptern.svg -w 1024 -o .build/brand.png` and `magick .build/brand.png -define icon:auto-resize=256,128,96,64,48,40,32,24,20,16 -depth 8 -type TrueColorAlpha assets/brand/hoptern.ico` from the repository root with an existing `.build/` directory.
- The filenames and visible product version use VERSION verbatim. For `0.1.0-rc.1`, dpkg compares `0.1.0~rc.1` below `0.1.0`. Inno uses numeric version `0.1.0.1`. RC revisions run from 1 to 65534. Final versions reserve revision 65535, so `0.1.0` uses `0.1.0.65535`. Check changes with `python3 -m unittest discover -s scripts` and `python3 scripts/release.py check`.

[Native candidates](../.github/workflows/ci.yml) builds, verifies, vets, race-tests and packages both native targets on PRs and main. [Package Hoptern](../.github/workflows/package.yml) runs only via Actions → Package Hoptern → Run workflow (select main and verify the commit SHA) or a version tag matching VERSION with an optional `v` prefix. Both jobs check out the same SHA. The aggregation job downloads **packages-linux** and **packages-windows** from that run and compares the extracted bytes with each native job’s checksums. It uploads **Hoptern-packages** with the four [named packages](../README.md#install-012) and a new `SHA256SUMS`. The outer Actions containers are excluded. No step tags, signs or publishes a release.

To repeat aggregation locally, extract the two platform artifacts from one commit into empty `artifacts/linux/` and `artifacts/windows/` directories. At that commit run `python3 scripts/release.py combine` with no existing `artifacts/release/`, then `(cd artifacts/release && sha256sum --strict -c SHA256SUMS)`.

The adjacent `hoptern.package` identifies development, installed and portable builds. Plain builds default to no automatic checks. Packaging reuses one executable and writes separate markers and inner checksums for the two distributions. Keep the marker beside the program. Use simulated releases in tests and never install a downloaded test asset.

To check both published assets for the current platform, set `HOPTERN_TEST_UPDATES=1` for `go test -count=1 -tags mygo_noinspector -run TestOfficialRelease -v ./internal/update`. This opt-in test contacts GitHub, downloads into temporary storage and verifies both packages without running them. The regular suite uses synthetic releases.

### Package checks

Run `bash scripts/smoke-linux.sh` after packaging with GTK, Xvfb, xauth, xfwm4, xdotool, x11-utils, desktop-file-utils, D-Bus and fakeroot. Its temporary dpkg database contains only Hoptern. CI also asks APT to simulate dependency resolution on Ubuntu. The Windows smoke script requires PowerShell 7.4+ on a clean GitHub-hosted runner because Inno modifies the current user’s registry and shortcuts. Both tests launch the installed and portable applications from unrelated working directories, check the loaded library and clean exit, and test upgrade from older installer metadata using the same application bytes. They check synthetic profiles, rules, a paused queue checkpoint and a pending edit through upgrade and uninstall.

On disposable Ubuntu 24.04, 26.04 and Windows 11 desktops, repeat installation and removal with the same verified packages. Test the desktop launcher, a real earlier installation when available and retained data after reinstall. Check IME composition, TUI rendering, independent tabs, both languages, themes, scale, native drops, editor recovery and tray loss by hand. See [user instructions](../README.md#install-012) for explicit cleanup. A cross-build or a virtual display cannot establish desktop compatibility.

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

## Terminal input and workspace checks

The Enter-copy adapter depends on the pinned MyGo event dispatch and selection internals. Recheck these on every MyGo change. With the verified VT library, run `go test -race -count=1 -tags mygo_noinspector -run 'Test(Terminal|WorkspaceLayout|GroupCreate|Find|ImportWorkspace)' ./cmd/hoptern`. Repeat on real X11 and Wayland desktops. Hold Enter with a local selection, switch focus to another control, open and dismiss a native menu, leave the application, return and release. Verify that the receiver got no input and the next independent Enter behaves normally. Repeat with keypad Enter, an active input method and a remote mouse application. Press Shift+Enter after a normal drag, with Shift held during a drag, and after releasing and pressing Shift again. Check for a correct copy and zero bytes at the receiver, including while the mouse button is down. After a click or scrollbar interaction, check that only the current local selection is copied. Without a local selection or with Enter copy disabled, verify normal Shift+Enter input. Check search navigation through live output, reflow and history eviction.

For the opt-in native message probes, use the same verified VT library. On Windows run `go test -count=1 -v -tags mygo_noinspector,hoptern_enter_probe -run TestTerminalEnterWin32 ./cmd/hoptern`. On each Ubuntu desktop run `GDK_BACKEND=x11 go test -count=1 -v -tags mygo_noinspector,hoptern_enter_probe -run TestTerminalEnterDesktop ./cmd/hoptern` or use `GDK_BACKEND=wayland` in a Wayland session. Follow the focus instructions in the probe window. This exercises native event ordering. Verify the system clipboard separately.

## Desktop preferences and recovery checks

Use a temporary home and a disposable configuration and data directory. The standard race suite covers backup references and rejected writes, live concurrency reductions, a private D-Bus tray watcher on Linux and exit immediately after an editor save. To repeat these checks locally, run the following after building.

```sh
MYGO_GHOSTTY_VT="$PWD/dist/libghostty-vt.so" go test -race -count=1 -tags mygo_noinspector -run 'Test(Backup|Experience|PreferencePages|LegacyManifest|LowerConcurrency|Tray|Window|QuitWithFreshEditorSave|ManualSessionLogging|PrivateApplicationLog)' ./cmd/hoptern ./internal/profile ./internal/transfer
```

On each real desktop, verify the native backup picker, tab labels, keyboard focus, hidden files, file associations and notification delivery. Check maximization, sidebar toggling and both splitters through a restart with a monitor removed. On Windows test the notification area and its overflow menu. On Linux test with and without a StatusNotifier host. Hide during a loopback transfer, restore via each tray action and remove the host while hidden. Verify that Quit shows the summary, Cancel keeps traffic running and a confirmed exit leaves a paused task and an unmonitored edit copy. Record synthetic terminal output in just one of two tabs and verify the status indicator and stop control.
