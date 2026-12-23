# Architecture

Hoptern runs as one Go desktop process. The product uses the root Go module. Keep package boundaries aligned with working features.

| Location | Responsibility |
| --- | --- |
| `cmd/hoptern` | Process startup, library loading, desktop shell, menus, dialogs, terminal tabs and UI state |
| `internal/profile` | Connection data, address parsing, preferences, exclusive access and atomic saves |
| `internal/remote` | SSH authentication, host trust, shared connections, PTY channels, independent file pool and cleanup |
| `internal/transfer` | Background file scheduler, directory scans, checkpoint verification and publication |
| `internal/credential` | Windows Credential Manager and Linux Secret Service, bound references and scoped deletion |
| `internal/localpty` | Shell selection, Linux PTYs and sessions, Windows ConPTY and per-tab jobs |
| `internal/storage`, `internal/winfile` | User directories, durable state writes and Windows handle operations |
| `assets` | Embedded brand and icon SVGs, mappings and licenses |
| `scripts` | Repeatable builds and checks |
| `docs` | Current behavior, design decisions and development instructions |

## Session ownership

A saved profile has a stable ID. Compatible interactive sessions may share a connection. Each shell owns a separate SSH channel and PTY. Closing a tab should end only its shell. Disconnecting a profile cancels its sessions and releases the corresponding transports. Late connection results must not recreate a closed tab.

The UI handles user intent and displays state. Keep blocking work outside UI callbacks. Preserve tab identity when switching, reconnecting or closing. A disconnected terminal keeps its visible output. Reconnect creates a new shell without replaying commands.

The manager reserves a transport generation before the tab starts asynchronous setup. Confirmation compares tab identities and retirement removes that generation before network cleanup. A tab keeps the endpoint snapshot it actually opened. The profile ID remains stable across edits.

Local and remote tabs share a resizable byte stream. Each local tab owns a controlling PTY and Linux session or a ConPTY and Windows Job Object. The Windows shell joins its job at process creation. Closing the job ends descendants. Output drains concurrently with console shutdown. Reopening a tab reuses its resolved program, argument vector and starting directory. No local process starts during workspace restoration.

## Port mappings

The configuration stores rules by stable profile and rule IDs. The UI owns temporary rules and live instances separately. Saving a running rule keeps its ID and transport reference. Only application startup and successful interactive terminal attachment dispatch automatic starts.

Each mapping reserves the interactive SSH generation before asynchronous authentication. Each accepted TCP stream owns a separate channel. Cancellation closes the listener and both stream ends, including incomplete SOCKS handshakes. Retirement detaches the generation before waiting briefly for remote listener cancellation. Remote bind, cancellation and keepalive share the single SSH global request slot. A bind can leave the queue on cancellation. Keepalive skips busy ticks and times only dispatched probes. When a remote bind or cancellation reply stalls, the caller reports an unconfirmed cancellation after one second. The listener worker retains its address until it can clean up a late reply or the transport closes. A failed transport invalidates its mappings without scheduling retries. File operations continue to use their separate pool.

## SSH policy and storage

Connection identity is a comparable snapshot of both endpoints including effective algorithm order, authentication choice, agent selection and credential version. The jump client belongs to the target transport. Each hop verifies its own raw host key. A connection probe owns a separate route, authenticates and closes it without opening a channel for a shell.

Configuration version 2 preserves M1 IDs and slash paths. Explicit groups hold empty folders and fold state. Recent connections reference the original IDs. A single writer publishes immutable snapshots by atomic rename. A remembered secret is bound to the profile and route identity. Replacement first creates a fresh item, then commits the new reference and retirement queue before removing the old item. Unconfirmed creates keep a cleanup-only reference. Locked services leave cleanup pending. Interactive replies never enter profile storage.

## SSH client configuration

`internal/sshconfig` reads `~/.ssh/config` into virtual profiles with a reserved `sshconfig:` ID and a fixed group label. They live only in the application's memory projection: `app.allData` combines them with saved profiles for route resolution, while `app.data` and its writer never see them. Host patterns, including `Host *` and negations, follow OpenSSH first-value precedence. `ProxyJump` resolves to a single hop, clearing any nested jump. Refresh replaces the whole projection before notifying the tree and transfer routes. The parser does not expand `Include` or `Match`.

## File connections and tasks

A FilePool uses its own SSH manager and shares the existing dial, authentication and known-host checks. A browser and each running task lease separate subsystem channels on the same effective route. Browser cancellation releases only that lease. The last reference closes the route. Profile disconnect stops queue dispatch before retiring file transports. A terminal generation can retire independently. The optional OpenSSH copy-data operation runs on a dedicated channel of the authenticated browser connection, with exclusive staging and no shell commands.

The application owns one transfer manager. Jobs keep stable batch, parent and task IDs. Each worker advances a sequential SHA-256 checkpoint after acknowledged writes. The scheduler defaults to four concurrent files and two per profile. It counts all in-flight leases under the queue mutex before each admission. Lower limits leave existing workers and destination locks intact. Retry timers remain outside active slots. Legacy installations take their original rate from the manifest. Once migrated, preferences supply the rate to both queue controls. Both queue views consume immutable snapshots at up to four updates per second. Scanned directories retain child records until the tree has settled. Re-enumeration skips known children and never follows links recursively.

Startup locks both roots in configuration then data order, sharing one lock if they coincide. It copies missing places and stages both legacy transfer files before publishing their directory. The data lock covers the versioned transfer manifest and recovery copy. Windows uses write-through replacement after flushing and closing the adjacent temporary file. Linux syncs the manifest directory after rename. One writer serializes atomic updates and flushes commit intent before publication. The route digest covers the original credential versions. Saved records omit credential references and startup only rebinds matching profiles. Recovery validates host fingerprints, source state, both content prefixes and staging ownership before payload writes. Acknowledged remote publication is persisted before cleanup. A retry in this phase can verify and remove private links but cannot recreate a moved destination. Uncertain results stay visible for intervention. Completion and cancellation normally last only for the current process.

Queue admission records the source type. A change requires a fresh selection. A parent with discovered children cannot change destination independently. Local names use filepath rules and remote names use POSIX rules. Platform-specific file opens, directory operations, publication and profile locking live in platform files. A foreign local path can be retained in a checkpoint but cannot dispatch. Changing a stopped download tree’s root keeps the original files, old partials, child IDs and conflict-renamed basenames. On explicit resume each parent must create or validate its directory before its children run. A canceled rescan cancels its waiting subtree in parent-first order, including when recovering older checkpoints. Previously completed files become paused verification jobs. They must match their saved digest or, for old records without a digest, the current source. Missing items wait for individual consent and mismatches use ordinary conflict handling. Uncertain commits must first be reconciled. Windows validates individual names before joining paths and serializes case aliases. The MyGo shell module opens local files using the native desktop association.

Normal transfers hash sequentially as writes succeed. They check the source handle and name, staging ownership and final size, propagate close failures and recheck destination conflicts. The byte counter may reach the file size before publication. Changes preserving size and modification time can evade metadata checks. Explicit SHA-256 comparison leases a separate authenticated channel, checks both host identities and reads both current files in full without modifying the task.

New uploads create one exclusive payload in a random private directory and store a random trailer outside the payload. A persisted RenameStage flag distinguishes them from older two-name records, which still require their independent witness. Resumption checks ownership, the marker and both confirmed prefixes before writing. The commit barrier precedes trailer removal. A sealed retry checks full contents. A missing payload after intent requires destination verification. An acknowledged rename permits only reconciliation and cleanup. SFTP v3 has no stable inode, so metadata and markers cannot distinguish a perfect clone made by someone with access to the private stage.

Standard SFTP RENAME requires rejection of existing names. Hoptern rechecks immediately before sending it. Nonconforming servers can race this check. Neither standard nor POSIX rename provides conditional replacement of a specific approved remote object, so upload conflicts offer rename, skip and cancel. Downloads use no-replace rename for new names and revalidate approved replacements. Windows binds a partial to the volume serial and file index, checks the link count and change time, and publishes or discards by handle. New Windows download partials request a protected current-user ACL. Windows preserves POSIX checks on the remote side. Remote directory and symlink moves operate on the entry itself. Server-side copying negotiates copy-data independently of hard links.

Cancellation keeps partials by default. Explicit removal runs only on a live writer before commit and never opens a replacement connection. Local cleanup checks the original inode and claims it without replacement. Remote cleanup writes a fresh marker through the exclusive creator handle and verifies it through the staging name. Cleanup permission does not survive a restart.

Forwarding rules and running listeners remain outside the file and terminal lifetimes.

## File views and editing

Only an explicit terminal menu action reads OSC 7. The path is a hint for the current authenticated SFTP route. It cannot select a different server. New terminals use ordinary SSH shell requests. The application never parses prompts or injects directory changes.

The UI groups completions by destination pane. Background listings carry the directory, view revision and interaction state through projection. They never navigate or focus a control. Native drops capture full paths from the filtered rows before asynchronous checks. Only a completed local file download with a process-local identity stamp offers a copy-only native drag. The worker records identity after publication. Drag start and the first request for each file URL format recheck the object and change metadata through a non-following open. A receiving application ultimately opens the supplied path itself. The native interface cannot pin that later open or provide a virtual SFTP file.

Each private working copy is keyed by the effective profile route digest, host and jump fingerprints and absolute remote path. Only the UI thread owns the session and its optional automatic upload permission. The watcher coalesces saves and freezes approved bytes in a separate file. One queue item at a time may use that copy. Its expected SHA-256 must match the streamed payload before publication. The next observation reads the working copy again, including saves made during upload. Explicit reload requires an idle copy whose local digest matches the last uploaded digest before and after download. A changed remote version gets a fresh working filename before the durable record switches, keeping late saves from an old editor separate.

SFTP v3 cannot conditionally replace a specific remote object. Even after an explicit confirmation, edited payloads use new names. The queue persists the excluded original path across retries. For editor snapshots on hard-link servers the worker persists LinkCommit before exclusive publication. If the link reply is lost, a remaining staged name cannot prove that publication failed. Recovery blocks replay and requests manual inspection. A recorded acknowledgement allows verified private-link cleanup only. Without hard links the ordinary SFTP rename constraints apply. Automatic uploads require an unchanged original and generate a fresh destination each time. No permission survives a profile disconnect or restart. Recovery binds pending snapshots to the existing queue and leaves monitoring disabled. The application exposes the count of pending copies independently of the transfer count.

For regular moves on servers advertising hard links, the exclusive link prevents a racing destination from being overwritten. Compare both names before and after privately claiming the source. POSIX rename between two private aliases leaves both names intact when they refer to the same object. Each move first probes this behavior with distinct files and with two links to one file. Failed capability checks retain the two full content comparisons. A failed identity check stops the operation and preserves the claim if already taken. No replacing rename targets a public path. SFTP still lacks conditional unlink and cannot exclude a public name change after the last check. A standard rename on a server that silently replaces destinations cannot preserve these guarantees.

## Portable configuration and desktop lifetime

Version 1 backup JSON uses an explicit projection of connection and preference fields. Local credential bindings, host trust, recent history, transfer checkpoints and editor state belong to the installation. A partial export uses identity digests to match referenced profiles. Merge allocates profile IDs before rebuilding jumps, favorites and rules. It rejects ambiguous targets, clears imported automatic starts, reconciles local credentials and publishes through the existing single writer before changing the live UI. Automatic dispatch remains confined to startup and successful terminal attachment.

MyGo stores normal bounds, display scale and maximization in the configuration directory's `window-state.json`. The profile snapshot retains sidebar state, shared file split and group folds. Recreating views never starts historical shells. A registered tray can keep the window hidden. Losing the tray host restores it. Only complete exit stops the queue and transports. The quit dialog samples working copies from disk independently of the watcher and treats unreadable copies as pending. Cancel does not revoke permissions or stop tasks.

Application lifecycle events and manually enabled terminal recordings use separate files in the private data directory's `logs` folder. A bounded per-shell channel copies output only while authorized. A stalled recorder stops on overflow so terminal traffic can continue. Desktop completion notices use counts only.

## Encrypted backups and recovery

The version 1 JSON projection stays independent of the age envelope. The envelope associates optional secrets with source IDs and indexes key bytes by content. Authentication and parsing finish before preview. The merge plan allocates target IDs once per commit attempt. The writer accepts secrets only for authorized, non-skipped targets. The application checks affected live routes again before enqueuing the write.

The profile snapshot commits a restore. A separate local journal tracks pending vault operations and app-created key files across a crash. Recovery compares journal records with committed references before compensation. Managed key cleanup requires local ownership records and checks for remaining references. External keys stay outside that lifecycle.

Xshell input is a separate projection of allowlisted connection fields. Incomplete sessions persist with `Auth=pending`, which fails SSH validation even for jump hosts. Only pending profiles may omit the username. An optional `AuthHint` preselects the editor method. New Xshell imports use Direct. Detected proxy and jump settings are disclosed in the preview and discarded. An explicit Xshell overwrite replaces the saved route with Direct. Untouched profiles and Hoptern backups retain `RoutePending` when set, requiring an explicit choice between Direct and a saved jump host. Both flags survive backup and restore. Opening an incomplete SSH or SFTP profile invokes the editor before creating a tab. Saving a valid configuration clears the hints. Private keys must be selected locally.

Xshell key labels are temporary, case-insensitive name digests scoped to the source archive. They group sessions for the picker without retaining session text. The picker validates only explicitly selected local files, then rechecks the content IDs of non-skipped choices before committing. Key bytes and name digests stay out of the profile. A pending draft may carry a local key path only with a key hint. The path prefills the editor and cannot authorize a connection. Once setup is complete, normal credential binding and encrypted backup rules apply.
