# Hoptern

[English](README.md) · [开发指南](docs/DEVELOPMENT.md) · [架构](docs/ARCHITECTURE.md)

Hoptern 是一款轻量级桌面 SSH 工作台，使用 Go、MyGo Native UI 和 libghostty-vt。当前 Linux 试用版支持连接分组与搜索、密码和私钥认证、主机指纹确认、多标签终端、断线重连、主题和缩放。

## 构建与启动

使用 Linux x86-64 图形桌面，准备 GTK 4、Go 1.27.5、Bash、Python 3 和常用 Linux 命令行工具。首次构建会获取缺失的 Go 依赖和原生库。

```sh
bash scripts/build-linux.sh
./dist/hoptern
```

移动程序时将 `libghostty-vt.so` 与可执行文件放在同一目录。构建脚本校验下载内容，程序启动时再次检查本地库。

## 第一次连接

输入 `user@host:port` 或 `user@[IPv6]:port`，选择认证方式，通过可信渠道核对主机指纹后再确认。Ctrl+Shift+T 在当前连接上新建 Shell，Ctrl+Shift+W 关闭单个标签。标签内断开主机只影响同一条 SSH 连接上的会话。连接树可在确认后断开该档案所有代次的连接。

从文件菜单或标签栏加号新建连接（Ctrl+Shift+N）、快速连接（Ctrl+Shift+Q）或打开 Linux 本地终端（Ctrl+Shift+L）。仅连接不会保存档案，可在标签菜单中另存。每个本地标签使用独立的交互式 Shell 和 PTY。在设置中填写 Shell 和初始目录的绝对路径，留空时使用系统账户的 Shell 和主目录。

配置和主机信任保存在用户配置目录，详见[本地数据](docs/DEVELOPMENT.md#local-data)。

## 开发范围

当前支持 Linux amd64。SFTP 传输、端口映射和 Windows 安装包仍在规划中。功能状态以当前分支实际实现为准。
