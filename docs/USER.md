# Hoptern · User guide

[Hoptern](../README.md) · [简体中文](USER.zh-CN.md)

## Install 0.1.3

Hoptern 0.1.3 targets Ubuntu 24.04 LTS and 26.04 on amd64 (GTK 4.14+) and Windows 11 x64.

Once 0.1.3 is published, choose your package below and download it with `SHA256SUMS` from the same [GitHub release](https://github.com/jacketzc/Hoptern/releases). To verify a build before publication, sign in to GitHub and check the commit SHA. For a successful [Package Hoptern](https://github.com/jacketzc/Hoptern/actions/workflows/package.yml) run, extract **Hoptern-packages**. For PR testing, extract **packages-linux** and **packages-windows** from the same [Native candidates](https://github.com/jacketzc/Hoptern/actions/workflows/ci.yml) run into separate folders. Each manifest covers the packages inside its Actions archive.

| File | Use |
| --- | --- |
| `hoptern_0.1.3_amd64.deb` | Run `sudo apt install ./hoptern_0.1.3_amd64.deb`, then open Hoptern from Applications or run `hoptern`. |
| `hoptern-0.1.3-linux-amd64.tar.gz` | Extract with `tar -xzf hoptern-0.1.3-linux-amd64.tar.gz`, enter the extracted folder and run `./hoptern`. |
| `Hoptern-0.1.3-x64-Setup.exe` | Install for the current user. The installer creates a Start menu entry and offers a desktop shortcut. On the final page, leave **Launch Hoptern** checked to open the app when you click **Finish**. Silent installs skip this step. |
| `Hoptern-0.1.3-windows-x64.zip` | Extract all files to a new folder and run `Hoptern.exe`. |

Verify the download **before** installing or extracting the inner packages. Run `sha256sum -c SHA256SUMS` on Linux or the following in PowerShell from the directory containing the manifest.

```powershell
Get-Content SHA256SUMS | ForEach-Object {
    $hash, $file = $_ -split '  ', 2
    if ((Get-FileHash -LiteralPath $file -Algorithm SHA256 -ErrorAction Stop).Hash -ne $hash) { throw $file }
}
```

Keep the program beside `libghostty-vt.so` or `ghostty-vt.dll`. The inner `SHA256SUMS` covers the program, library, `hoptern.package` and `LICENSES.txt`. The application verifies the library at startup. See the [build guide](DEVELOPMENT.md#build) for source builds and third-party notices.

Windows Setup checks the selected installation folder. If prompted, save your work, quit Hoptern from the notification area and click Retry. You can also cancel and install later.

**Upgrade and removal.** Quit fully, including the tray, before installing a newer package or switching portable folders. All editions use the same [user directories](DEVELOPMENT.md#local-data). Back them up first. Remove the DEB with `sudo apt remove hoptern`, use Windows Settings → Apps → Installed apps, or remove only the extracted program files. Uninstall leaves profiles, trust, vault entries, checkpoints, logs and edits in place. For explicit cleanup, first save unuploaded copies from `edits`, resolve transfers and clear saved secrets in the profile editor. Quit and review the linked directories before manually removing only the Hoptern files you no longer need. A JSON export alone cannot restore that data.

[Workspace](images/workspace-linux.png) · [Port mappings](images/mappings-linux.png) — Linux candidate on a virtual display with synthetic profiles.

## Working with 0.1.3

- Test a connection in the editor. Review fingerprints for the jump host and destination separately. Stop returns to the draft. Testing never saves a password. For a saved profile, choose Remember during login to store a password or key passphrase after authentication.
- Right-click a terminal tab to start a new shell to the right or below. Two standalone terminals can also share a split. To move a running terminal between groups, drag its tab to a pane edge.
- Click a pane to focus it. Ctrl+Shift+Enter toggles its maximized view. Right-click a member tab or pane and choose **Remove from split group** to keep the session running in a separate tab.
- Click the colored group marker to hide or show its tabs without changing the active terminal. **All tabs** includes hidden members. Right-click the marker to rename or recolor the group, ungroup its terminals or confirm closing them all.
- On Windows, open Git Bash from File or +. For portable Git, select its bin/bash.exe in Settings. The normal local terminal keeps its own shell.
- Review multiline or control-character pastes before sending. Check the target and optionally remove trailing line breaks. Ctrl+W reaches the shell by default. Enable the extra close shortcut only if you can spare Bash’s delete-word shortcut.
- In File → Import configuration, open [Tabby config.yaml](TABBY.md) or drop it onto Connections. Review SSH groups, local keys and duplicates. Complete missing login details and explicitly choose a route for profiles with proxy or jump settings. Encrypted input, non-SSH profiles, secrets, scripts, forwarding rules and host trust are outside this import.
- Drop files onto a saved SSH tab or pane. Check the sources and remote directory on the file tab before confirming. The directory comes from that shell’s OSC 7 report or defaults to the remote home. Review any proposed alternate destination before uploading.

## Check for updates

Upgrade from 0.1.1 manually. Starting with 0.1.2, release packages check GitHub anonymously for a newer stable release about five seconds after startup and at most once every 24 hours, including while in the tray. Disable automatic checks in **Settings → General** or check manually via **Help → Check for updates**. Click the status bar version when an update is available to view details, defer for 24 hours or skip that version.

Confirm the installed or portable format before starting the download. Closing the details or hiding to the tray lets it continue. Hoptern checks the size and SHA-256. Digests from the same source verify integrity and cannot replace an independent signature. If verification fails or the Linux cache filesystem lacks anonymous temporary files or birth times, visit the official release page. Open the download folder, save your work and quit fully. Run the installer yourself or extract to a fresh directory. Hoptern never runs the downloaded file.

## First connection

Enter `user@host:port` or `user@[IPv6]:port`, select an authentication method and verify the server fingerprint against a trusted source. Use Ctrl+Shift+T to open another shell for the current connection and Ctrl+Shift+W to close the active tab. Middle-click any tab to close it. Disconnecting a terminal connection also stops sibling shells and mappings on that SSH transport. The tree can disconnect every generation of a saved profile after confirmation.

Use File or the tab strip’s + menu for a new connection (Ctrl+Shift+N), quick connect (Ctrl+Shift+Q), or a local terminal (Ctrl+Shift+L). Connect once leaves no saved profile. Save it later from the tab menu. Each local tab runs its own interactive shell in a PTY. Settings accepts absolute paths for the shell and starting directory. The starting directory defaults to home. Linux uses the account shell. Windows uses ConPTY and looks for PowerShell 7, Windows PowerShell, then CMD. For WSL, select `wsl.exe` and use e.g. `["-d", "Ubuntu"]`. Arguments are passed directly. Keep secrets out of settings.

The app stores profiles, preferences and host trust under the user configuration directory. See [data handling](DEVELOPMENT.md#local-data).

## Connection and terminal tools

- Create folders with the folder button. Use the context menu for subfolders, moves, favorites, copying, batch selection and deletion. Drag folders to reorder, or drag a profile onto a folder or another profile. **Quick copy** saves a duplicate immediately. **Clone and edit…** opens a new draft from any host. Both keep the key path and saved jump host, but clear saved credentials, favorites, legacy algorithm consent and legacy choices. Cloning a config host drops its virtual group and uses Direct. If it used ProxyJump, choose a saved jump host in the editor to restore that route. **Recent** starts collapsed. Click its heading to expand or collapse it, or right-click to clear the list. Only successful saved sessions enter the list.
- A fixed, read-only `~/.ssh/config` group stays at the top of Connections. It starts collapsed. Click the heading to expand or collapse it. The group heading’s right-click menu offers Refresh only; hosts cannot be edited, moved or deleted there. Refreshed hosts use the `Host` alias as their name, apply `Host *` and pattern matches with OpenSSH first-value precedence, and resolve `ProxyJump` through a single hop. `ProxyJump none` selects Direct. Gateway aliases use matching host settings, with user and port overrides applied separately for each route. Fields not present in the file use current application defaults. These hosts are in-memory and never enter backups or saved profiles. `Include` is ignored. `Match` blocks are skipped until the next `Host`. `LocalForward`, `RemoteForward` and `DynamicForward` directives accumulate across matching Host blocks as read-only entries in Port mappings. They start manually from Port mappings and require explicit confirmation for non-loopback listeners. A mapping's display name uses the `#` comment on the single physical line immediately above the directive (the last one when several comments stack); otherwise it falls back to a label derived from the forward addresses. Refresh clears selections and listener approvals for config rules. Removed rules and changes to forwarding or the SSH route stop the affected listeners. Restart them manually. To create a separate mapping while filtering by a config host, select a saved SSH profile.
- Test uses the current editor values and a fresh SSH connection. Verify host keys for the jump and destination separately. Testing never opens a shell. On the Basic tab, choose Direct or select Jump host and pick a saved direct profile. On the Advanced tab, enter timeout and keepalive intervals in seconds. Blank fields and zero inherit global settings, initially a 15 second timeout and no keepalive. Preview fonts and colors on the Terminal tab.
- Choose an existing Agent identity by SHA256 fingerprint or use interactive prompts. Agent forwarding is disabled. Passwords and key passphrases are temporary by default. You can choose Remember when saving a profile or when signing in with a saved profile. During sign-in, Hoptern saves the credential only after authentication succeeds. Saving requires Windows Credential Manager or an unlocked Linux Secret Service. Windows uses the local OpenSSH Agent pipe. If a credential cannot be retrieved, enter it for this session. If the Agent is unavailable, select another authentication method explicitly. Clear or replace a saved value from the editor. No plaintext fallback is used.
- Configure algorithm order under Settings → SSH or override individual groups in a profile. Legacy choices require per-profile opt-in. See the tab menu for negotiated details. Existing sessions keep their connection settings.
- Switch between Islands (the default on first launch or upgrade) and Classic in **Settings → General** while sessions stay open. Right-click a saved group and choose **New connection** to start with its full path. Edit the path as needed. Saving selects the new connection. Connect separately.
- In a local or SSH terminal, press Enter or Shift+Enter to copy the current local selection. Both shortcuts work with keypad Enter. Disable this default in **Settings → Terminal**. When tmux captures the mouse, hold Shift while dragging to select locally. Without a local selection, both keys go to the terminal. Clipboard failures may be undetectable.
- Each terminal has a 10 MiB scrollback budget by default. Enter a whole number from 1 to 500 MiB in terminal settings. Larger budgets can increase memory use. Changes apply to new and reconnected terminals.
- Ctrl+Shift+F searches the active screen and loaded scrollback. Enter and Shift+Enter move between matches. Aa uses exact case within rendered rows. Esc returns to the terminal. Drag tabs to reorder. The tab menu includes rename and close actions. Settings includes keyboard shortcuts, Ctrl+K behavior, terminal font, line height, color, selection and right-click preferences.

Opening an M1 configuration preserves IDs and settings. Once saved in version 2, use a separate configuration directory for older binaries.

## Backups and desktop preferences

Plain and encrypted backups include the layout style, Enter copy preference and history budget when you export preferences. Only importing preferences applies these values. Missing fields retain local values. Window geometry and update settings stay on this device. Older clients may reject new backups.

Choose **File → Export backup** or right-click a saved connection, batch selection or group. Search by name, host or user. Required jump hosts are listed separately. Preferences are optional. Save outside the active configuration and data folders.

Encrypted `.hoptern` files require a new password of at least 12 characters. Spaces matter. A lost password cannot be recovered. Saved passwords, private keys and passphrases are opt-in each time. Include jump secrets separately and reselect each key file. A key and its passphrase in one archive share the same backup password. Plain JSON (up to 16 MiB) omits these secrets and vault references but can expose hosts, users, paths, programs and arguments. Neither format transfers host trust, tasks, edit copies, logs or history.

Use **File → Import configuration** or drop files onto Connections. Review the selection, group, paths, programs and arguments. Skip duplicates by default, rename copies or confirm overwrite. Replacing credentials needs separate consent. If you uncheck a jump host that a selected connection needs, Hoptern keeps the route and imports only the jump host configuration. Its backup password, key contents and passphrase stay excluded even when you allow credential replacement. For a newly added jump host that uses a private key, choose its key in the editor before connecting. If editing a jump host would clear saved passwords or key passphrases for dependent connections, Hoptern lists those connections before saving. Cancel to keep editing, or confirm and re-enter the affected credentials the next time you connect. Favorites or mappings alone need matching local profiles. Imported mappings have both automatic starts disabled. Import opens no connections. Stop affected sessions, transfers and mappings before changing their targets.

Windows restores secrets to Credential Manager and keys to the data folder under `keys`. Unencrypted keys rely on local file permissions. Removing the last reference offers to delete a managed key. Keeping it is the default. If the vault is unavailable, retry or restore configuration only.

**Xshell** imports are under **File → Import configuration → Choose Xshell files (.xts, .xsh)**. Open a compatible ZIP-based `.xts` export or select multiple `.xsh` session files. To import a whole directory, use **Choose Xshell Sessions folder**. The preview selects all readable SSH sessions by default. Check the destination group and how to handle duplicates, then choose **Import**. The result shows how many sessions were imported, skipped or rejected. If an archive fails, select session files or a folder instead.

The preview flags populated password, key reference and passphrase fields. It matches `UserKey` by name against nonempty `.pri` files under `UserKeys` in the same archive without opening their contents. If the method is missing and the fields agree, the editor suggests password or private key authentication.

**Link local keys (optional)**. In Xshell, use **Tools → User Key Manager** to export private keys in OpenSSH format. Keep their original names when possible. In the import preview, click **Choose OpenSSH keys…** to select several files at once. Review the suggestions and use the drop-down under a session for renamed or ambiguous files. Names alone cannot verify key identity. Sessions referencing the same key in an archive share one choice. You can also select **Clear key links** or skip this step and still import the sessions.

Hoptern saves only the selected paths. Keep the files in place. On first open, confirm the connection and enter the password or key passphrase as needed. Check the remember option before saving to use Windows Credential Manager. After setup, an encrypted `.hoptern` backup can include saved credentials and confirmed private keys.

An overwrite keeps a previously confirmed Direct password or key login when the host, port, username, authentication method and key path all match. Changing the identity or route, including clearing the key path, removes the saved credential.

New Xshell sessions default to **Direct**. Confirming **Overwrite** switches duplicate profiles to Direct and removes their saved jump settings. Choose **Skip** or **Rename copies** to keep the original profiles. The preview flags proxy and jump settings that will be skipped. If a session needs a jump host, choose one in **Edit** before connecting. You can import sessions with a missing username or authentication method. Double-click a session marked **Setup needed** or choose **Edit**. Missing fields have a red border and an inline prompt that clears as you fill them in. Import never opens a connection. Hoptern ignores saved Xshell secrets, key paths, scripts, host trust and proprietary settings. Synthetic tests cover Xshell 7 and 8, including UTF-16 sessions with the Xshell 8.1 `[SessionInfo]` header.

**Settings → General** restores window geometry, sidebar and file split by default. Terminal font size is independent of UI zoom. Session history stays closed. On Windows, **Enable system tray** and **Hide to tray when closing the window** are on by default. Upgrading keeps your saved preferences. Linux needs a StatusNotifier host, which may require a desktop extension. Wayland controls window placement. If the tray is unavailable, closing follows the normal quit flow. Hiding keeps tasks running. **File → Quit** and **Quit** in the tray show one summary of live terminals, unfinished transfers, mappings and pending edits when applicable. Cancel keeps work running.

Under **Help**, open the log or configuration folder, visit the project, report an issue or view version and license information. The application log keeps at most 512 startup and exit events within 64 KiB. To record one terminal, choose **Start session log** from its tab menu and confirm. The status bar shows a stop control. Each new shell starts with recording disabled. Plaintext `session-*.log` files may include echoed commands or secrets. Delete these files manually.

## Port mappings

The toolbar and column headings stay visible as you scroll through rules. In a narrow window, the play, stop and plus icons start selected rules, stop selected rules and create a mapping. Scroll the table horizontally for individual actions. If a remote stop is unconfirmed, check the server before dismissing the warning, even if you already deleted the rule.

Open **Port mappings** from the activity bar or right-click a saved profile for a filtered view. The profile editor lists the same rules. No terminal is required. Local forwarding connects a local listener to a remote target. Remote forwarding connects a remote listener to a local target. The SSH server controls remote binds and may override the requested address. SOCKS5 listens locally and uses SSH for each client-selected destination (TCP CONNECT only, no authentication). Keep the loopback default unless other devices should have access. Non-loopback binds require explicit confirmation.

Choose **Start only**, **Save only** or **Save & start**. Use More → Save to profile to keep a temporary rule without interrupting its streams. Select rows to start or stop together. Click a name for active connections and byte counts for this run. Listening does not guarantee that the target is reachable.

Both automatic starts are off by default. Enable app launch or successful terminal connection per rule. Tests, file browsing and transfer reconnects do not trigger them. Closing tabs leaves mappings running. Stopping one closes its listener and streams. Disconnecting the profile or quitting stops mappings but keeps saved rules. Deleting a profile removes its rules.

## Files and transfers

Right-click a saved profile or an SSH tab and choose **Open file manager**. Save a temporary connection first. The left pane shows local files and the right pane uses a separate SFTP connection. Enter a path or double-click a folder. Use F5 to refresh, Ctrl+F to filter and Ctrl+H to toggle hidden files. The pane menus include favorites, columns, permissions and file operations. Deletion is permanent. Inspect links before following them.

Use Upload, Download, Ctrl+Enter or drag between panes. You can drop files and folders from the system file manager onto a remote directory or the empty area of the remote pane. Click `..` or the up arrow to go to the parent directory. The two lists and the queue scroll independently. The file panes start with 70% of the available height. Drag the divider to resize the queue. Collapsing it preserves the split for that tab.

On a fresh installation, double-clicking a regular file uploads from the left or downloads from the right into the opposite pane’s current directory. Only the clicked file transfers. In **Settings → Files**, you can independently choose to open local text or edit a remote copy. Older profiles without a local choice keep opening text, and the saved remote choice is preserved. Enter and the Open command never initiate an upload. On a remote regular file, Enter still downloads even when double-click is set to edit. Confirm or cancel any pending SSH drop before starting another upload in that tab.

Opening and editing require a regular, non-executable text file with a supported extension such as `.txt`, `.md` or `.json`. Hoptern asks Linux for the default plain-text application and Windows for the default `.txt` editor. If Windows cannot identify a supported editor, Hoptern shows a warning. If a file is rejected, explicitly choose Upload or Download to transfer it. In **Settings → Files**, choose a trusted editor for remote copies, initial folders and whether to show hidden files in new panes. Blank folders use the last location or home. Customize file-list actions under **Shortcuts**. Rename or move remote files, directories and symbolic links. Moving a link leaves its target in place. Copying regular files on the server requires `copy-data` version 1.

The activity bar’s **Transfers** page and the file tab’s bottom panel share one queue. Closing a tab leaves transfers running. Use the task menu for progress, pause, resume, retry and conflict decisions. **Settings → Transfers** defaults to four simultaneous tasks, two per profile, unlimited speed and batch completion notifications. Lowering concurrency lets active tasks finish. Both the queue menu and settings change the same speed limit in bytes per second (zero means unlimited). Disconnecting the whole profile pauses its transfers. Manual pauses survive reconnects. After restart, open Transfers and explicitly resume pending work.

An ordinary transfer starts by streaming into a separate temporary file and counts acknowledged bytes. With no conflict the payload travels once. At 100% Hoptern still has to close the files, check source metadata, staging size and destination conflicts, and publish. Concurrent edits that preserve size and modification time may go undetected. Choose **Compare SHA-256** from a completed file’s menu to read both current files in full and see whether they match, differ or could not be compared.

Cancel keeps partial files by default. For a single file still transferring, you can request removal of verified temporary files in the cancel dialog. Check the resulting status. If ownership is uncertain or the connection drops, cleanup stops. Offline, paused, batch and committing tasks do not offer removal. Resumed uploads also retain temporary files because the original creation handle is no longer open.

New file and directory uploads work without hard links. Ordinary uploads use standard SFTP rename and rely on the server rejecting an existing destination. Servers that allow replacement leave a race between the final check and rename. Downloads can replace a checked regular file with confirmation. Batch decisions default to off. Only the original task can resume after identity, source, staging and both prefix checks.

When an upload conflicts, Hoptern opens the conflict dialog automatically on the matching SFTP tab or the Transfers page. Choose rename, skip or cancel, or close the dialog and double-click the task later. **Overwrite file** requires regular files on both ends and server support for `posix-rename@openssh.com`. Check the host and paths before confirming again. Batch consent applies only to this batch and route and expires on restart. Changed targets require fresh approval. Replacement destroys the original content and preserves ordinary rwx bits only. Special bits are cleared and ownership, group, ACLs, extended attributes and hard links may change. Another writer can still race the final check and path-based replacement. After disconnection, leave staging files intact while the result is uncertain.

With focus in a file list, Enter opens the current row, Backspace goes up and Alt+Left or Alt+Right walks history. Ctrl+A selects visible rows, Ctrl+L edits the address, Ctrl+Shift+N creates a folder, F2 renames and Delete asks for confirmation. Esc leaves address or filter editing. Outside file lists Ctrl+Shift+N keeps its connection shortcut.

The SSH tab and terminal context menus reuse the matching file tab. Hoptern reads the shell’s OSC 7 directory on request. Without a usable directory it shows the last location or home. Right-click a terminal for its menu. With right-click paste enabled, Shift+right-click opens the menu without pasting, even when a terminal program tracks the mouse. **Open terminal** and the remote folder menu start a new SSH login shell. SSH shell requests cannot set a starting directory. Hoptern displays the selected path and sends no commands.

On Windows, use **Go** or Favorites for This PC, accessible drives, Desktop, Downloads, Documents, your user folder and UNC paths. To copy a remote file to another application, first choose **Download to…** and save it locally. In Transfers, use the **Drag out** handle on the completed file’s row. The native interface needs a real local path. Direct remote drags, directories and UNC downloads are excluded. Download again if the file has changed.

Completed transfers refresh the matching destination pane and briefly highlight visible arrivals. Double-click a completed download to reveal it in the system file manager. The task menu opens the destination folder, copies paths and clears finished records. **Review** opens a problem even inside a collapsed folder.

After changing a directory download’s local path, resume the tree to rebuild folders and check previously completed files in the new location. Matching files stay in place. For each missing file choose **Download again** in its details. Different contents require a conflict decision. Original files and partials stay at the old location. Skipping a conflicting directory also cancels its waiting descendants. Other folders continue.

On servers supporting hard links and verified POSIX rename behavior, moving or renaming a regular file checks file identity without downloading its contents. If only hard links are usable, Hoptern still reads the file four times to check both names before and after moving the source into a private directory.

## Edit remote files

Right-click a supported remote text file and choose **Edit** or **Edit with…**. Pick a trusted text editor. Hoptern opens a private working copy and uses a safe text extension. Saving prompts you to upload under a new name. SFTP cannot safely replace a specific version, so the original remains untouched. If it changes, review the conflict before saving a separate file. The queue also reserves the original name. With hard links, Save As creates the new name exclusively and reads back the staged file before cleanup. If the server’s reply is lost, inspect the remote files before canceling the task and saving again.

Optional automatic upload applies only to this editing session. Each subsequent save uses a fresh suffix and creates a separate remote file. Closing the file tab leaves monitoring and transfers running. Use **Edit copies** to stop monitoring, find a retained copy or resume editing after restart. Disconnecting the profile or quitting ends automatic approval. Restart never uploads on its own. Copies remain in the data directory under `edits` and may contain sensitive content.

If the remote original changes, close the editor and choose **Edit copies → file path → Reload from server…**. Save pending changes and finish any queued upload first. Confirming a changed version keeps the old local file, stops monitoring and clears automatic approval. Select **Resume editing** to open the new copy.

## Local paths

Use drive paths such as `D:\文件` or UNC paths such as `\\server\share\folder` on Windows. The SFTP pane always uses case-sensitive POSIX names. For a reserved name or case conflict, open the transfer details and rename or skip. For a stopped top-level task, choose **Change local path** and enter an absolute path including the file or folder name. Resume explicitly. Changing the download path keeps the old partial and starts a new local file.

## Gallery

Windows 11 candidate with temporary profiles and synthetic data.

- [Four SSH shells in Islands](images/light.png)
- [Split terminals in dark mode](images/dark.png)
- [Connection editor](images/editor.png)
- [SFTP and transfers](images/files.png)
- [Port mappings](images/mappings.png)
- [Xshell and Tabby import](images/import.png)
- [PowerShell, Git Bash and SSH](images/mixed.png)
