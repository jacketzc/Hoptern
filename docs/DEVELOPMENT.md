# Development

## Build

From the repository root on Linux amd64, run `bash scripts/build-linux.sh`. Output goes to `dist/`. Run `./dist/hoptern` with a graphical session. The root VERSION file is embedded for the About dialog and status bar. Keep the version checks in the build script and library loader consistent when changing the terminal dependency. Preserve the icon attribution in `assets/icons/LICENSE`.

## Focused checks

For changes to application logic, use the relevant packages. A full check of the current application packages is available with a Go race detector toolchain and C compiler on Linux.

```sh
go test -race -count=1 -tags mygo_noinspector ./cmd/hoptern ./internal/...
go vet -tags mygo_noinspector ./cmd/hoptern ./internal/...
```

Use isolated local fixtures and throwaway identities. For UI changes, inspect the affected interactions in the running application. Avoid image-difference tests for styling. Documentation-only changes need link and diff checks.

For the VT integration cases, build first and set `MYGO_GHOSTTY_VT="$PWD/dist/libghostty-vt.so"` to the verified library. Set `HOPTERN_TEST_KEYRING=1` to include the private D-Bus and GNOME Keyring fixtures. The tests create their own bus, isolated home, temporary Agent and loopback keys. They require dbus-daemon, gnome-keyring-daemon, ssh-agent and ssh-add. Keep any desktop smoke test on a temporary home and configuration.

## Local data

On Linux the default is `~/.config/hoptern/` or `$XDG_CONFIG_HOME/hoptern/`. The current app stores profile data and preferences in `profiles.json`, host trust in `known_hosts` and uses a configuration lock. Passwords and private-key passphrases default to session input. Explicitly saved credentials use Linux Secret Service via github.com/godbus/dbus/v5 v5.2.2 (BSD-2-Clause). The profile may store a key path. Never include configuration files, terminal output, real hostnames, network addresses or credentials in public examples or screenshots.

## File tests and storage

The profile lock also protects `transfers/tasks.json`, its recovery copy and per-profile `places-*.json` files. These contain private paths and connection metadata. Keep them out of version control and reports. Transfer payloads stay on the source and destination filesystems. The Linux implementation uses openat2 and renameat2. SFTP uses github.com/pkg/sftp v1.13.9 (BSD-2-Clause) and github.com/kr/fs v0.1.0 (BSD-3-Clause). Include their license notices with packaged binaries.

Run the loopback interruption and restart checks with the normal build tag. The file tab test needs the verified terminal library. The server-side copy tests use a local OpenSSH sftp-server executable when installed.

```sh
MYGO_GHOSTTY_VT="$PWD/dist/libghostty-vt.so" go test -race -count=1 -tags mygo_noinspector -v -run 'Test(FileTraffic|FileResume|FileTabLifetime|DisconnectFileTasks|ServerSideCopy)' ./cmd/hoptern
```

TestFileTraffic counts SFTP DATA and WRITE bytes separately from the private marker. Its 2 MiB fixture expects one payload pass. The acceptance digest and explicit SHA-256 comparison run outside that interval. TestFileResume checks transport loss, clean shutdown and crash recovery in both directions, including the first resumed write and a single destination publication.

## Repository hygiene

Keep only maintained source, tests, reusable build tools, licensed assets and current documentation under version control. Unit tests live beside their Go packages. Put generated outputs in `dist/` and transient run evidence or milestone notes in `.build/`. Keep receipts and review transcripts in the local development session. Add new packages, packaging files or workflows only with their first working use.

For historical context, inspect the tree at [ec837914](https://github.com/jacketzc/Hoptern/tree/ec83791462040de605e9a4d3cf82548d19b92eff). Use `git show ec837914:M1-REPORT.md` or `git ls-tree -r ec837914 -- T0-R1 artifacts` from a clone with that history. These records are not required for a build.
