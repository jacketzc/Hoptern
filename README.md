# Hoptern

[简体中文](README.zh-CN.md) · [Development](docs/DEVELOPMENT.md) · [Architecture](docs/ARCHITECTURE.md)

Hoptern is a lightweight desktop SSH workspace built with Go, MyGo Native UI and libghostty-vt. The current Linux preview supports saved connections, password, private key, SSH Agent and keyboard-interactive authentication, host fingerprint confirmation, independent terminal tabs, TCP port mappings and SFTP transfers.

## Run on Linux x86-64

Use a graphical desktop with GTK 4, Go 1.27.5, Bash, Python 3 and standard Linux build utilities. The first build needs access to the Go dependencies and the native library unless already cached.

```sh
bash scripts/build-linux.sh
./dist/hoptern
```

Keep `libghostty-vt.so` beside the executable. The build script verifies the downloaded library. The executable checks the local library before loading it.

## First connection

Enter `user@host:port` or `user@[IPv6]:port`, select an authentication method and verify the server fingerprint against a trusted source. Use Ctrl+Shift+T to open another shell for the current connection and Ctrl+Shift+W to close the active tab. Middle-click any tab to close it. Disconnecting a terminal connection also stops sibling shells and mappings on that SSH transport. The tree can disconnect every generation of a saved profile after confirmation.

Use File or the tab strip’s + menu for a new connection (Ctrl+Shift+N), quick connect (Ctrl+Shift+Q), or a local Linux terminal (Ctrl+Shift+L). Connect once leaves no saved profile. Save it later from the tab menu. Each local tab runs its own interactive shell in a PTY. Settings accepts absolute paths for the shell and starting directory. Blank fields use the account shell and home directory.

The app stores profiles, preferences and host trust under the user configuration directory. See [data handling](docs/DEVELOPMENT.md#local-data).

## Connection and terminal tools

- Create folders with the folder button. Use the context menu for subfolders, moves, favorites, copying, batch selection and deletion. Drag folders to reorder, or drag a profile onto a folder or another profile. Clear recent connections from the Recent heading. Only successful saved sessions enter the list.
- Test uses the current editor values and a fresh SSH connection. Verify host keys for the jump and destination separately. Testing never opens a shell. On the Basic tab, choose Direct or select Jump host and pick a saved direct profile. On the Advanced tab, enter timeout and keepalive intervals in seconds. Blank fields and zero inherit global settings, initially a 15 second timeout and no keepalive. Preview fonts and colors on the Terminal tab.
- Choose an existing Agent identity by SHA256 fingerprint or use interactive prompts. Agent forwarding is disabled. Passwords and key passphrases are session inputs unless you explicitly remember them while saving a profile. Linux Secret Service must be available and unlocked. Clear or replace a saved value from the editor. No plaintext fallback is used.
- Configure algorithm order under Settings → SSH or override individual groups in a profile. Legacy choices require per-profile opt-in. See the tab menu for negotiated details. Existing sessions keep their connection settings.
- Ctrl+Shift+F searches the active screen and loaded scrollback (10 MiB budget). Enter and Shift+Enter move between matches. Aa uses exact case within rendered rows. Esc returns to the terminal. Drag tabs to reorder. The tab menu includes rename and close actions. Settings includes keyboard shortcuts, Ctrl+K behavior, terminal font, line height, color, selection and right-click preferences.

Opening an M1 configuration preserves IDs and settings. Once saved in version 2, use a separate configuration directory for older binaries.

## Port mappings

Open **Port mappings** from the activity bar or right-click a saved profile for a filtered view. The profile editor lists the same rules. No terminal is required. Local forwarding connects a local listener to a remote target. Remote forwarding connects a remote listener to a local target. The SSH server controls remote binds and may override the requested address. SOCKS5 listens locally and uses SSH for each client-selected destination (TCP CONNECT only, no authentication). Keep the loopback default unless other devices should have access. Non-loopback binds require explicit confirmation.

Choose **Start only**, **Save only** or **Save & start**. Use More → Save to profile to keep a temporary rule without interrupting its streams. Select rows to start or stop together. Click a name for active connections and byte counts for this run. Listening does not guarantee that the target is reachable.

Both automatic starts are off by default. Enable app launch or successful terminal connection per rule. Tests, file browsing and transfer reconnects do not trigger them. Closing tabs leaves mappings running. Stopping one closes its listener and streams. Disconnecting the profile or quitting stops mappings but keeps saved rules. Deleting a profile removes its rules.

## Files and transfers

Right-click a saved profile or an SSH tab and choose **Open file manager**. Save a temporary connection first. The left pane shows local files and the right pane uses a separate SFTP connection. Enter a path or double-click a folder. Use F5 to refresh, Ctrl+F to filter and Ctrl+H to toggle hidden files. The pane menus include favorites, columns, permissions and file operations. Deletion is permanent. Inspect links before following them.

Use Upload, Download, Ctrl+Enter or drag between panes. You can drop files and folders from the system file manager onto a remote directory or the empty area of the remote pane. Opening a local file uses the desktop default application. Opening a remote file downloads it. Remote move and rename support regular files on servers with hard links. Server-side copying of regular files requires both `copy-data` and `hardlink@openssh.com`.

The activity bar’s **Transfers** page and the file tab’s bottom panel share one queue. Closing a tab leaves transfers running. Use the task menu for progress, pause, resume, retry and conflict decisions. The queue menu sets a global speed limit in bytes per second (zero means unlimited). Disconnecting the whole profile pauses its transfers. Manual pauses survive reconnects. After restart, open Transfers and explicitly resume pending work.

Uploads and downloads use private staging files. Resume rechecks both host keys where applicable, the connection settings, source and staged content. A changed prefix stops the transfer. Use a new name to restart safely. The queue distinguishes source checks, staging checks, published data verification and cleanup. Reaching 100% of payload bytes does not mean these checks have finished.

Cancel keeps partial files by default. For a single file still transferring, you can request removal of verified temporary files in the cancel dialog. Check the resulting status. If ownership is uncertain or the connection drops, cleanup stops. Offline, paused, batch and committing tasks do not offer removal. Resumed uploads also retain temporary files because the original creation handle is no longer open.

New file and folder uploads require `hardlink@openssh.com` version 1 for exclusive publication. Without it, Hoptern blocks the upload before creating remote directories or sending file data. Downloads remain available. Remote directories and links cannot be moved or renamed safely with the available SFTP operations. SFTP cannot atomically limit replacement to the approved file. For upload conflicts, rename the incoming file, skip it or cancel.

## Scope

The current implementation targets Linux amd64. Forwarding and Windows packaging are planned. Feature status follows the code in this branch.
