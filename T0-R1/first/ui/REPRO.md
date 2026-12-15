# Hoptern T0 复现与依赖

本机使用两个独立候选。主探针目录执行下列步骤。网络夹具从同一仓库的独立提交 `a5747c9e7f77c7ffa5cc2c5f775ceced9618c724` 读取，原工作树为会话下的 `trees/t0-net/netprobe`。保留两棵树，勿合并。全程仅本机回环随机端口，内存 Ed25519 密钥，固定对端，回显端不解释命令。只用无敏感信息的测试文本与文件。

## 固定输入

- [Go 下载清单](https://golang.google.cn/dl/?mode=json) 中 Go 1.27.5 windows-amd64.zip，BSD-3-Clause。官方 Google 下载分段拼接，SDK SHA-256 见 evidence/manifest.log。Go 1.27.3 为 MyGo 模块下限。本次采用同一稳定分支的补丁版。无全局安装。
- [MyGo beta.13](https://github.com/egoist/mygo/releases/tag/v1.0.0-beta.13)，commit fbcf77d06fc99d7571974b5dc8e1c98bbdc32995，MIT。Terminal 同模块，使用 Options.Conn、Resize、SetFont、ClipboardDeny、NoClipboardWrite。Scrollback 参数单位为约计字节，本探针用 10 MiB，不能据此确认产品要求的 10,000 行。UI 使用 ui.Table、Split、Tree、SelectMany、DragRows、OnDataDrop、Themed、Context.SetZoom。Native 路径不需要 WebView，Linux 依赖 GTK 4 和可用图形栈，详见模块 docs/getting-started.md。未验证 Linux 动态装载闭包。
- [原生库清单](https://github.com/egoist/mygo/blob/v1.0.0-beta.13/plugins/terminal/mygo-plugin.json) 指向 [Ghostty befcdfd2c3a1](https://github.com/ghostty-org/ghostty/tree/befcdfd2c3a1cb24d9ec886e93c95b2b5daa7028)，[MIT](https://github.com/ghostty-org/ghostty/blob/befcdfd2c3a1cb24d9ec886e93c95b2b5daa7028/LICENSE)。直连超时后经 gh-proxy.com 转取清单中的 GitHub Release，两份库均匹配清单和程序内固定哈希。发布前仍须核实二进制构建来源、传递许可与应附声明。没有维护私有分支。
- Go 代理 goproxy.cn 和 proxy.golang.org，启用 Go 模块校验，具体版本与 h1 见两份 go.mod、go.sum。按已验证组合暂锁 x/crypto v0.57.0（MyGo 同版本）、pkg/sftp v1.13.10（独立夹具），不把查询到的 v1.13.13 视为已验证。上游为 golang.org/x 及 github.com 下对应模块。pkg/sftp 为 BSD-2-Clause，kr/fs、x/*、cloudflare/circl 为 BSD-3-Clause，purego 为 Apache-2.0，go-text/typesetting 及测试工具为 Unlicense OR BSD-3-Clause。manifest.log 记录 LICENSE 摘要和两个产物实际链接的模块，缓存内测试依赖不一定进入二进制。
- 资源包 SHA256SUMS 逐文件检查无差异。原样使用 hoptern.svg 与 Lucide 0.456.0 terminal.svg，ISC / Feather MIT 见 assets/LICENSE。Logo 仅限验证，商标与分发待维护者确认。

## 运行

PowerShell 在空的实验输出目录中放置程序与同目录原生库。下例从主探针源码根执行。只在依赖准备时联网，首次启动前断开外网可进一步检查干净机分发。

```powershell
$env:GOWORK='off'
$env:GOTOOLCHAIN='local'
$env:CGO_ENABLED='0'
$env:GOARCH='amd64'
go version
go mod download
go mod verify
go vet ./...
$mod=go list -m -f '{{.Dir}}' github.com/egoist/mygo
$files=(Get-Content "$mod/plugins/terminal/mygo-plugin.json" -Raw | ConvertFrom-Json).libraries[0].files
$out=New-Item -ItemType Directory (Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString()))
foreach($os in 'windows','linux'){
  $env:GOOS=$os
  $dir=New-Item -ItemType Directory "$out/$os"
  $entry=$files."$os-amd64"
  $lib="$dir/$($entry.name)"
  Invoke-WebRequest $entry.url -OutFile $lib
  if((Get-FileHash $lib).Hash -ne $entry.sha256){throw 'library mismatch'}
  $exe=if($os -eq 'windows'){'probe.exe'}else{'probe'}
  go build -trimpath -buildvcs=false -ldflags '-s -w' -o "$dir/$exe" .
  if($LASTEXITCODE){throw 'build failed'}
  Get-FileHash "$dir/$exe"
}
$env:GOOS='windows'
$env:GOPROXY='off'
$env:MYGO_GHOSTTY_VT="$out/windows/ghostty-vt.dll"
& "$out/windows/probe.exe" -mode check
go test -trimpath -ldflags '-s -w' -count=1 -run '^(TestNoClipboardWrite|TestClipboardReadDeny)$' -v github.com/egoist/mygo/plugins/terminal
go test -count=1 -trimpath -ldflags '-s -w' -v .
```

系统凭据测试仅对本次随机名称做会话级写入、读回、删除、确认不存在。目录测试用 Go t.TempDir。网络夹具在其自身模块按 netprobe/README.md 执行，离线前先在该目录 go mod download。实际来自两个工作树的测试均使用 Go 1.27.5。实验二进制路径中的 windows 在本次会话记作 LAB/win，linux 记作 LAB/linux。

桌面遵循 Human 优先，AutoDev 原生预览指定仓库，命令为 `powershell.exe -NoProfile -NonInteractive -ExecutionPolicy RemoteSigned -File <绝对路径>/measure.ps1 -Bin <绝对路径>/probe.exe`，只影响当前进程。测量脚本自行关闭探针。手测另启动 `probe.exe -mode manual`，以 Exit 或系统关闭按钮退出。仅观测真实窗口，禁止将内部回调视作系统拖放。

1. 终端测试中英文、Emoji、焦点、选取与复制粘贴、Ctrl+C，切换 Tab、18pt、Zoom、Theme、Dialog 并调整窗口。服务端只解析 PTY 请求，显示控制键和回显，未接入真实 OS PTY 或 shell。受控 Ubuntu 端实测 Vim、htop、tmux 需另配白名单测试端，核对 stty size、鼠标、颜色、滚动、备用屏及粘贴。
2. Files 中滚动表格，调分隔，多选后拖至右栏 Remote / child，再从系统拖入专用临时文件和子目录。仅记录目标收到的数量，不读取内容。核对源仍在、放置位置、不同缩放的命中。跨文件系统内容与 SHA-256 另验，禁止伪造拖出路径。
3. 双平台在不同缩放及两块显示器重复，跟随系统主题需真实切换。Ubuntu 上赋予 probe 执行权限，核对 GTK、显示协议、动态库、托盘支持与无托盘退出。空缓存断外网首启，核对进程与监听退出。清除自建测试目录及会话项，保留日志。
