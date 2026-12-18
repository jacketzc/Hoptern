# Hoptern

[简体中文](README.zh-CN.md) · [Development](docs/DEVELOPMENT.md) · [Architecture](docs/ARCHITECTURE.md)

Hoptern is a lightweight desktop SSH workspace built with Go, MyGo Native UI and libghostty-vt. The current Linux preview supports saved connections, password and private-key authentication, host fingerprint confirmation and independent terminal tabs.

## Run on Linux x86-64

Use a graphical desktop with GTK 4, Go 1.27.5, Bash, Python 3 and standard Linux build utilities. The first build needs access to the Go dependencies and the native library unless already cached.

```sh
bash scripts/build-linux.sh
./dist/hoptern
```

Keep `libghostty-vt.so` beside the executable. The build script verifies the downloaded library. The executable checks the local library before loading it.

## First connection

Enter `user@host:port` or `user@[IPv6]:port`, select an authentication method and verify the server fingerprint against a trusted source. Use Ctrl+Shift+T to open another shell for the current connection and Ctrl+Shift+W to close one tab. A tab disconnects only its own SSH connection and its sibling shells. The tree can disconnect every generation of a saved profile after confirmation.

Use File or the tab strip’s + menu for a new connection (Ctrl+Shift+N), quick connect (Ctrl+Shift+Q), or a local Linux terminal (Ctrl+Shift+L). Connect once leaves no saved profile. Save it later from the tab menu. Each local tab runs its own interactive shell in a PTY. Settings accepts absolute paths for the shell and starting directory. Blank fields use the account shell and home directory.

The app stores profiles, preferences and host trust under the user configuration directory. See [data handling](docs/DEVELOPMENT.md#local-data).

## Scope

The current implementation targets Linux amd64. SFTP transfers, forwarding and Windows packaging are planned. Feature status follows the code in this branch.
