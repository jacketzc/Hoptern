# Architecture

Hoptern runs as one Go desktop process. The product uses the root Go module. Keep package boundaries aligned with working features.

| Location | Responsibility |
| --- | --- |
| `cmd/hoptern` | Process startup, library loading, desktop shell, menus, dialogs, terminal tabs and UI state |
| `internal/profile` | Connection data, address parsing, preferences, exclusive access and atomic saves |
| `internal/remote` | SSH authentication, host trust, shared connections, PTY channels, independent file pool and cleanup |
| `internal/transfer` | Background file scheduler, directory scans, checkpoint verification and publication |
| `internal/credential` | Linux Secret Service sessions, bound references and scoped deletion |
| `internal/localpty` | Linux account shell resolution, PTY, session leadership and child cleanup |
| `assets` | Embedded brand and icon SVGs, mappings and licenses |
| `scripts` | Repeatable builds and checks |
| `docs` | Current behavior, design decisions and development instructions |

## Session ownership

A saved profile has a stable ID. Compatible interactive sessions may share a connection. Each shell owns a separate SSH channel and PTY. Closing a tab should end only its shell. Disconnecting a profile cancels its sessions and releases the corresponding transports. Late connection results must not recreate a closed tab.

The UI handles user intent and displays state. Keep blocking work outside UI callbacks. Preserve tab identity when switching, reconnecting or closing. A disconnected terminal keeps its visible output. Reconnect creates a new shell without replaying commands.

The manager reserves a transport generation before the tab starts asynchronous setup. Confirmation compares tab identities and retirement removes that generation before network cleanup. A tab keeps the endpoint snapshot it actually opened. The profile ID remains stable across edits.

Local and remote tabs share a resizable byte stream. Each local tab owns a separate controlling PTY and Linux session. No local process starts during workspace restoration.

## Port mappings

The configuration stores rules by stable profile and rule IDs. The UI owns temporary rules and live instances separately. Saving a running rule keeps its ID and transport reference. Only application startup and successful interactive terminal attachment dispatch automatic starts.

Each mapping reserves the interactive SSH generation before asynchronous authentication. Each accepted TCP stream owns a separate channel. Cancellation closes the listener and both stream ends, including incomplete SOCKS handshakes. Retirement detaches the generation before waiting briefly for remote listener cancellation. Remote bind, cancellation and keepalive share the single SSH global request slot. A bind can leave the queue on cancellation. Keepalive skips busy ticks and times only dispatched probes. When a remote bind or cancellation reply stalls, the caller reports an unconfirmed cancellation after one second. The listener worker retains its address until it can clean up a late reply or the transport closes. A failed transport invalidates its mappings without scheduling retries. File operations continue to use their separate pool.

## SSH policy and storage

Connection identity is a comparable snapshot of both endpoints including effective algorithm order, authentication choice, agent selection and credential version. The jump client belongs to the target transport. Each hop verifies its own raw host key. A connection probe owns a separate route, authenticates and closes it without opening a channel for a shell.

Configuration version 2 preserves M1 IDs and slash paths. Explicit groups hold empty folders and fold state. Recent connections reference the original IDs. A single writer publishes immutable snapshots by atomic rename. A remembered secret is bound to the profile and route identity. Replacement first creates a fresh item, then commits the new reference and retirement queue before removing the old item. Unconfirmed creates keep a cleanup-only reference. Locked services leave cleanup pending. Interactive replies never enter profile storage.

## File connections and tasks

A FilePool uses its own SSH manager and shares the existing dial, authentication and known-host checks. A browser and each running task lease separate subsystem channels on the same effective route. Browser cancellation releases only that lease. The last reference closes the route. Profile disconnect stops queue dispatch before retiring file transports. A terminal generation can retire independently. The optional OpenSSH copy-data operation runs on a dedicated channel of the authenticated browser connection, with exclusive staging and no shell commands.

The application owns one transfer manager. Jobs keep stable batch, parent and task IDs. Each worker advances a sequential SHA-256 checkpoint after acknowledged writes. The scheduler admits four concurrent files, at most two per profile, and keeps retry timers outside active slots. Both queue views consume immutable snapshots at up to four updates per second. Scanned directories retain child records until the tree has settled. Re-enumeration skips known children and never follows links recursively.

The profile lock covers a versioned transfer manifest and its recovery copy. One writer serializes atomic updates and flushes commit intent before publication. The route digest covers the original credential versions. Saved records omit credential references and startup only rebinds matching profiles. Recovery validates host fingerprints, source state, both content prefixes and staging ownership before payload writes. Acknowledged remote publication is persisted before cleanup. A retry in this phase can verify and remove private links but cannot recreate a moved destination. Uncertain results stay visible for intervention. Completion and cancellation normally last only for the current process.

Queue admission records whether the selected source is a directory. A type change requires a fresh selection. A parent with discovered children cannot change destination independently. SFTP v3 and OpenSSH POSIX rename cannot compare and replace a specific approved object atomically. Uploads therefore publish only by exclusive hard link. Existing targets require rename, skip or cancellation.

For uploads the unsealed payload is hashed on the same verified handle that trims the private marker after the durable commit barrier. The sealed payload, published file and two private names are independently checked. SFTP v3 exposes no stable inode or content generation for sharing proof across truncation, publication and removal. Download verification reopens the source to detect edits that preserve length and timestamp. Bounded parallel SFTP reads apply to verification blocks. Payload writes and checkpoint advancement remain sequential.

Cancellation keeps partials by default. Explicit removal runs only on a live writer before commit. It never opens a replacement connection. Local cleanup checks the original inode and claims it without replacement. Remote cleanup challenges both private names with a fresh marker written through the original handle outside the payload. Cleanup permission does not survive a restart.

Forwarding rules and running listeners remain outside the file and terminal lifetimes.
