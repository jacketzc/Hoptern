# Architecture

Hoptern runs as one Go desktop process. The product uses the root Go module. Keep package boundaries aligned with working features.

| Location | Responsibility |
| --- | --- |
| `cmd/hoptern` | Process startup, library loading, desktop shell, menus, dialogs, terminal tabs and UI state |
| `internal/profile` | Connection data, address parsing, preferences, exclusive access and atomic saves |
| `internal/remote` | SSH authentication, host trust, shared connections, PTY channels and cleanup |
| `assets` | Embedded brand and icon SVGs, mappings and licenses |
| `scripts` | Repeatable builds and checks |
| `docs` | Current behavior, design decisions and development instructions |

## Session ownership

A saved profile has a stable ID. Compatible interactive sessions may share a connection. Each shell owns a separate SSH channel and PTY. Closing a tab should end only its shell. Disconnecting a profile cancels its sessions and releases the corresponding transports. Late connection results must not recreate a closed tab.

The UI handles user intent and displays state. Keep blocking work outside UI callbacks. Preserve tab identity when switching, reconnecting or closing. A disconnected terminal keeps its visible output. Reconnect creates a new shell without replaying commands.

## Future boundaries

Local shells should reuse the terminal view while keeping a separate local process and PTY lifecycle. A local tab must not require an SSH profile. File transfers will use a separate file transport and persistent task records so closing a terminal cannot interrupt a transfer. Forwarding rules and running listeners have distinct lifetimes. These responsibilities are planned and do not require empty packages.

When UI changes start spanning packages, extract one coherent component at a time into `internal`. Keep build and behavior changes separate from moves.
