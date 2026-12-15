# T0 网络夹具 · t0-net

只有 Go 集成测试。基线 `13cf4d2f247accfde0a97bbe71069767e8a60776`，本轮 [实跑日志](evidence.txt) 含协商、拒绝、双向哈希和清理结果。以下 PASS 仅覆盖列出的 Windows 本机实验。

| 范围 | 结果 | 实测及边界 |
|---|---|---|
| V14 | PASS | `TestV14` 交换客户端 KEX、Cipher、MAC 和主机算法的顺序，读取实际双向结果，逐组构造无交集并检查 `AlgorithmNegotiationError.What`。固定主机公钥不符时拒绝。私钥和 Agent 都用 `NewSignerWithAlgorithms` 限制 RSA SHA-2，签名返回格式和服务端 `VerifiedPublicKeyCallback` 一致。无交集时两者均未签名。 |
| V15 | PASS | `TestV15` 断交互后文件继续，断文件后下一块失败。同一端口重认证，按连续写入确认的 1,048,583 B 偏移恢复。核对档案、端点、用户、主机指纹、方向、固定路径、源大小和秒级 mtime、临时长度、两侧前缀。篡改源或临时内容且长度不变也拒绝。提交前重读两侧完整 SHA-256，提交后再读最终文件。 |
| V16 | PASS | `TestV16` 对 Local、Remote、SOCKS5 各测正常停止、断线、SSH 拒绝。只接受自建连接和固定 IPv4 CONNECT 帧，双向各转 2 B。检查 TCP EOF、4 个转发协程退出和端口重绑。Remote 另验实际分配端口及 `cancel-tcpip-forward`。断线由各自监听端观察到 SSH Wait 返回后关闭监听。 |
| V17 独立认证与进程内 Agent | PASS | `TestV17IndependentAuth` 用私钥建立交互，文件侧单独拒绝后再以 Agent 成功认证，SSH 会话 ID 不同。原交互 channel 在文件认证失败、SFTP 关闭及文件连接关闭后持续可用。Agent 仅为 `net.Pipe` 上的 `agent.ServeAgent` 和内存 keyring。 |

## 离线复现

在本目录用 PowerShell，便携 Go 的 bin 已在 PATH，GOMODCACHE 指向预填充模块缓存。测试只用 127.0.0.1 随机端口，连接双方地址相互核对。密钥仅在内存，文件仅在测试临时目录。无 shell、外部服务、系统 Agent、用户 SSH 配置或凭据访问。

```powershell
$env:GOENV = 'off'
$env:GOWORK = 'off'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOCACHE = Join-Path $env:TEMP 't0-net-4f8a79-cache'
go version
go mod verify
go vet -mod=readonly ./...
go test -mod=readonly -count=1 -timeout=120s -trimpath '-ldflags=-s -w' -v .
go test -mod=readonly -count=10 -timeout=120s -trimpath '-ldflags=-s -w' .
```

- Windows 25H2 26200.9974 amd64，Ryzen 9 9900X，约 32 GiB RAM。Proxy 提供 Go 1.27.5（BSD-3-Clause，go.exe SHA-256 `CD2B16395B939317E74E2237612EBD7A95CCA6D423427F71905FB26341CDB109`），CGO 关闭。10 轮复测通过，用时 6.593 s。
- Proxy 离线缓存中的 github.com/pkg/sftp v1.13.10（BSD-2-Clause）、github.com/kr/fs v0.1.0、golang.org/x/crypto v0.57.0、golang.org/x/sys v0.50.0（后三者 BSD-3-Clause）。按各模块 LICENSE 核对。[go.sum](go.sum) 记录本地模块校验值，未联网查验。首次构建缺 x/sys v0.48.0，改用缓存的 v0.50.0。首轮签名拒绝断言预期普通认证失败，实为 `no common public key signature algorithm`，已针对固定版本修正并复测。

## 口径与未测项

- V15 使用确定性 4,194,323 B 文件、单个 32 KiB 应用缓冲、顺序 ReadAt/WriteAt。默认协商见日志，AES-GCM 自带完整性。仅累计成功复制区间，排除重连、重读校验、关闭和提交。上传 222.03、下载 185.80 MiB/s。HeapAlloc 为整个测试进程复制前后两次快照，包含服务端和 GC 影响，不能推出峰值或工作集上限。
- 文件端仅开放固定临时目录内的受限操作。上传经 SFTP Rename，夹具和本地下载均以同目录硬链接排他发布新名称，再移除临时名。目标已存在则保留，测试方将冲突文件另存后才重验提交。依赖文件系统和服务端能力，未证明原子覆盖、掉电持久性、并发路径替换防护或进程重启恢复。检查点仅在内存。
- NOT RUN 包括 Linux、系统 Agent/凭据库、剪贴板、首次信任交互、密码与键盘交互、实际跳板、网络分区及进程强杀。后续可在单级跳板的 SSH channel 上以 `NewClientConn` 二次握手，两段分别固定身份与算法。远端释放时刻依赖服务端检测断线。10 GB、100 次生命周期和同条件 OpenSSH 90% 对照均 NOT RUN，待在授权双平台隔离环境补测并采集峰值、资源趋势及吞吐。
