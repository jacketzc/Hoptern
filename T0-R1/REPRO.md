# T0-R1 复测入口

在 Windows 11 x64、PowerShell 7 和 Git for Windows 2.56.0 上运行。仅用维护者提供的解压副本。工作目录为本文件所在目录。逐条检查原生命令退出码，非零立即停止并保留失败日志。对 measure.ps1 还需核对每个子进程的 exit 行。隔离 Agent 若超时，先核对本次专用 socket 与子进程归属再清理，勿触碰已有 Agent。主程序和网络测试分别使用两个 go.mod，不建跨模块工作区。先运行文件校验。仅准备依赖时联网。使用短路径和全新临时输出目录。不要从测试终端输入任何密码或个人数据。

## 来源

首轮 [主探针](first/ui/REPRO.md) 含依赖来源、许可及原始复现命令，[网络夹具](first/network/netprobe/README.md) 含算法、偏移与进程内 Agent 的约束。历史说明内的会话路径仅是来源记录。在包内将主探针目录映射为 first/ui，N 和旧的 trees/t0-net/netprobe 映射为 first/network/netprobe。首轮 [报告](first/ui/T0-REPORT.md)、[主模块锁](first/ui/go.sum)、[网络模块锁](first/network/netprobe/go.sum)、[模块许可与制品](first/ui/evidence/manifest.log) 均为逐字节快照。

1. 从 [Go 分发站](https://go.dev/dl/) 取得 go1.27.5.windows-amd64.zip，核对 [machine.log](evidence/machine.log) 的 sdk.zip 行后将解压后的 go/bin 加入本进程 PATH。R1 从 Google 官方镜像分段取得并校验总摘要。Go 代理优先 goproxy.cn，回退 proxy.golang.org，启用 Go 校验，按两份 go.sum 固定依赖。
2. MyGo/Terminal v1.0.0-beta.13 未升级，原生库取自 [插件清单](https://github.com/egoist/mygo/blob/v1.0.0-beta.13/plugins/terminal/mygo-plugin.json)。本轮经 gh-proxy.com 转取该 GitHub Release。Windows 与 Linux 的 SHA-256 必须同时匹配清单及 machine.log。prepare.ps1 仅在新临时副本中复用校验过的 MyGo 模块内部 pty 源文件及 MIT 声明，不修改框架或原快照。这是实验夹具，内部 API 不保证稳定。
3. 所有运行都在同一 VM。go build 使用 -trimpath -buildvcs=false 和 -ldflags '-s -w'。首轮代理下载及旧报告中的离线设置仅供历史参考，R1 以此处步骤为准。

## 复建

```powershell
$ErrorActionPreference='Stop'
if($PSVersionTable.PSVersion -ge [version]'7.3'){$PSNativeCommandUseErrorActionPreference=$true}
$src=$PWD.Path
Get-Content SHA256SUMS | ForEach-Object {
  $h,$p=$_ -split '  ',2
  if ((Get-FileHash -LiteralPath $p).Hash -ne $h) { throw $p }
}
$lab=(New-Item -ItemType Directory (Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString()))).FullName
$env:GOWORK='off'
$env:GOTOOLCHAIN='local'
$env:GOENV='off'
$env:CGO_ENABLED='0'
$env:GOARCH='amd64'
$env:GOCACHE="$lab/build"
$env:GOMODCACHE="$lab/mods"
$env:GOPROXY='https://goproxy.cn|https://proxy.golang.org'
foreach ($dir in 'first/network/netprobe','first/ui') {
  Set-Location "$src/$dir"
  go mod download
  go mod verify
  if ($LASTEXITCODE) {throw 'module integrity'}
}
$mod=go list -m -f '{{.Dir}}' github.com/egoist/mygo
$files=(Get-Content "$mod/plugins/terminal/mygo-plugin.json" -Raw|ConvertFrom-Json).libraries[0].files
foreach ($os in 'windows','linux') {
  $d=New-Item -Type Directory "$lab/$os"
  $f=$files."$os-amd64"
  $path=Join-Path $d $f.name
  Invoke-WebRequest $f.url -OutFile $path
  if ((Get-FileHash $path).Hash -ne $f.sha256) {throw 'library'}
}
$env:GOPROXY='off'
$env:MYGO_GHOSTTY_VT="$lab/windows/ghostty-vt.dll"
& "$src/extra/prepare.ps1" -Out "$lab/final"
foreach ($os in 'windows','linux') {
  $env:GOOS=$os
  $suffix=if($os -eq 'windows'){'.exe'}else{''}
  foreach($pair in @(@("$src/first/ui",'probe'),@("$lab/final/ui",'measure'))) {
    Set-Location $pair[0]
    go build -mod=readonly -trimpath -buildvcs=false -ldflags '-s -w' -o "$lab/$os/$($pair[1])$suffix" .
    if($LASTEXITCODE){throw 'build'}
  }
}
$env:GOOS='windows'
Copy-Item -Recurse "$lab/final/ui" "$lab/manual"
Set-Location "$lab/manual"
git -c core.autocrlf=false apply --no-index -p3 --unidiff-zero "$src/extra/manual.patch"
if($LASTEXITCODE){throw 'manual source delta'}
go build -trimpath -buildvcs=false -ldflags '-s -w' -o "$lab/windows/r1.exe" .
Set-Location "$lab/final/net"
go test -mod=readonly -trimpath '-ldflags=-s -w' -c -o "$lab/windows/net.test.exe" .
Get-FileHash "$lab/windows/*","$lab/linux/*"
```

## 网络与 Windows

仅开放进程内或 127.0.0.1 随机端口，不可改为公网或任意目标。V17 用 Git for Windows 自带 ssh-agent -D，清空继承的环境，仅在 t.TempDir 的新 socket 上生成、加入、验证并移除一把内存随机密钥。不访问系统已运行的 Agent。平台凭据测试只操作本次随机项。仅在当前用户同意的测试环境执行。

```powershell
Set-Location "$src/first/network/netprobe"
go test -mod=readonly -count=1 -trimpath '-ldflags=-s -w' -v .
Set-Location "$lab/final/net"
go vet ./...
go test -mod=readonly -trimpath -count=1 -timeout 120s -ldflags '-s -w' -run 'TestUnknownPrefix|TestProcessExit|TestIsolatedAgent' -v .
Set-Location "$src/first/ui"
& "$lab/windows/probe.exe" -mode check
go test -mod=readonly -trimpath -count=1 -ldflags '-s -w' -v .
go test -mod=readonly -trimpath -count=1 -ldflags '-s -w' -run '^(TestNoClipboardWrite|TestClipboardReadDeny)$' -v github.com/egoist/mygo/plugins/terminal
Set-Location "$lab/final/ui"
go vet ./...
Copy-Item "$src/extra/handles_windows_test.go" .
go test -trimpath -ldflags '-s -w' -run '^TestHandleTrend$' -count=1 -v .
Copy-Item "$src/extra/policy_windows.go" .
go build -trimpath -buildvcs=false -ldflags '-s -w' -o "$lab/windows/policy2.exe" policy_windows.go echo.go r1.go
Set-Location $lab
go run "$src/extra/imports.go" windows/measure.exe windows/ghostty-vt.dll linux/measure linux/libghostty-vt.so
```

policy_windows.go 是单独入口，只在其他构建结束后复制。真实桌面经人工同意，Human 操作优先。先运行手测版，输入 r1 和中文，点击 Files，把专用资源管理器目录内的文件与子目录同时拖至右栏树下 Remote / child 大区域。观察 drop 2，核对日志中两个 fixture 标记。拖动分隔条，Ctrl 多选两行内部拖放。点 Zoom 重试外拖。Files 切回终端，核对输入法候选、焦点、中文、茶杯 Emoji、Tab、Ctrl+C、测试文字选择复制粘贴、Theme 和字号，正常关闭。不要粘贴已有剪贴板内容。核对源摘要。

```powershell
$env:R1_DROP="$lab\drop"
New-Item -Type Directory "$lab/drop/folder" -Force
Set-Content "$lab/drop/fixture.txt" 'R1'
Set-Content "$lab/drop/folder/nested.txt" 'R1'
& "$lab/windows/r1.exe" -mode manual
Get-FileHash "$lab/drop/fixture.txt","$lab/drop/folder/nested.txt"
& "$lab/windows/r1.exe" -mode pty
& "$lab/windows/policy2.exe"
& "$src/extra/measure.ps1" -Bin "$lab/windows/measure.exe" -Net "$lab/windows/net.test.exe"
```

pty 模式固定运行 bash --noprofile --norc 的 stty size 循环，不解释键盘命令。vim 模式固定运行系统 Vim，不加载用户配置。measure.ps1 依次测试 vim、cycle、stable。cycle 在约 4.5 秒时另启网络测试进程，重复 12 次双向故障恢复。只统计 UI 进程的工作集、句柄与单核 CPU。完成后检查测试子进程、回环监听、临时凭据和文件，仅清除本次创建的目录。

## Ubuntu 补验

维护者复制本包，先 sha256sum -c SHA256SUMS。使用相同版本 Go linux/amd64 与模块锁，在 Ubuntu 24.04 x86_64 的新临时目录重建。准备步骤可用 pwsh，使用 Linux 本地编译或在 Windows 步骤中带走由维护者校验的 linux/measure 与 linux/libghostty-vt.so，仅在授权机器赋予程序执行权限。清除 Windows 的 MYGO_GHOSTTY_VT 覆盖，核对 GTK 4、动态链接和显示协议。运行 check、pty、manual、cycle，复跑两个网络模块测试。Linux 需另配临时 Secret Service 会话、独立 OpenSSH Agent、真实 IME、文件管理器与系统托盘环境。Windows 专有凭据、句柄、序号脚本不能替代 Linux 实测。双端还需干净机断网首启与退出、多屏不同 DPI、真实 TUI 交互及大文件对照。
