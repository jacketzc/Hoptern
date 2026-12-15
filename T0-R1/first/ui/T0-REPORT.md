# Hoptern T0 技术验证报告

**CONDITIONAL**。Windows 11 原生窗口、libghostty-vt 与 Go SSH 回环已运行，尚缺 Ubuntu 24.04 实机、真实交互程序、完整桌面和干净机分发证据。没有足够依据锁定产品技术栈或启动 T1。**本次仅完成 T0，未执行 T1–T6**。

- Hoptern 本地空库基线 `13cf4d2f247accfde0a97bbe71069767e8a60776`。只为 AutoDev 建立空 HEAD，无产品文件。会话 `4f8a79b4aa86183848090c1a`，下文路径相对会话目录。
- 主探针在 `repos/c41f859af96c324808be996f8a3a01e2`。Release 源码 `be737ccd3241f70a53317b03e9332d3b53bcac9d`，后续 `012c3d2d553ea188b94a13e11b2072e442cbc955` 增加 Windows 测试与行尾规则。复构建摘要相同。N 表示独立提交 `a5747c9e7f77c7ffa5cc2c5f775ceced9618c724` 的 `trees/t0-net/netprobe/evidence.txt`。未合并两个候选。
- 复现及许可见 [REPRO.md](REPRO.md)。Go 1.27.5、MyGo/Terminal v1.0.0-beta.13、Ghostty befcdfd2c3a1、x/crypto v0.57.0、pkg/sftp v1.13.10 仅建议锁为复测组合。使用原始 Logo 和指定 Lucide 0.456.0。没有更换技术方案。
- W 为维护者确认的 Windows 11 x86_64 VM，U 为 Ubuntu 24.04 x86_64。以下日志均在 [evidence](evidence/) 中，D 为 desktop.log，C 为 check.log，M 为 manual.log。D 的切换、窗口隐藏和滚动由程序调用真实控件，人工观测单列。U 无本地系统或获准测试端，表内 U 全部 BLOCKED，须在实机重复各行。P08 为 P1，其余均按 P0 能力门禁。

|门禁|平台|结果|实测依据|限制与补验|
|---|---|---|---|---|
|P01|W / U|BLOCKED / BLOCKED|C 中加密 SSH session、pty-req、echo、Ctrl+C、80×24 到 115×37。D 有窗口缩放和字号后的服务端行列|夹具接受 PTY 协议并回显，不分配操作系统 PTY。补真实远端 stty size 与每档窗口交叉核对|
|P02|W / U|BLOCKED / BLOCKED|C 验证备用屏进入返回及文本恢复|未接真实 Vim、htop、tmux。补全屏颜色、鼠标、滚动、粘贴|
|P03|W / U|PASS / BLOCKED|D 每 120 ms 切换一个视图并发标记，20/20 回显，隐藏后仍可收发。C 关闭 19 个后另一通道继续|单连接 20 个独立 SSH channel，轻载。补长输出、人工连续输入、关闭视图关联性与延迟分位|
|P04|W / U|BLOCKED / BLOCKED|C 断言中文标记，M 为手测进程记录|未获完整中英文 IME 候选、焦点、字体回退及选择复制粘贴的人工确认|
|P05|W / U|PASS / BLOCKED|D 后台生成排序 100,000 行，前缀筛出 10,000，双列跳至 50000、99999、0，累计构造 38→80→118→156 个单元格。local.log 实枚举 2,048 个含中文名空文件 3.4986 ms|仅虚拟化与后台处理能力。筛选只计数，未实测 SFTP 10 万目录及滚动帧延迟|
|P06|W / U|BLOCKED / BLOCKED|Split、SelectMany、DragRows、子目录 drop 区，M|缺多选、分隔和实际落点观测。 仅复制意图，不写目标，跨文件系统源保留和哈希须补验|
|P07|W / U|BLOCKED / BLOCKED|M 未见拖放回调，未获人工结果。native.log 为四次自动化通道失败，真实窗口预览成功|补各缩放档位与实际子目录命中，禁止用模拟拖放替代|
|P08|W / U|DEFERRED / BLOCKED|固定版 docs/ui/drag-and-drop.md 明确 FileData 只提供既有路径，未发现虚拟文件承诺接口|未实拖出。建议显式下载，待维护者批准，禁止用空占位文件|
|P09|W / U|BLOCKED / BLOCKED|D 调用深浅主题、继承主题、弹窗与表树，切换中有隐藏回显|需人工核对菜单、弹窗、状态、各控件和系统主题变更，未验证全套语义颜色|
|P10|W / U|BLOCKED / BLOCKED|D 单屏比例 2，UI 75/90/100/110/125/150/175/200%，服务端 171×50 到 65×16，回到 100% 后 18pt 对应 70×20|单显示器。补系统 100–200% 和混合 DPI 跨屏，输入候选、拖放与 8–32pt 字号独立性|
|P11|W / U|PASS / BLOCKED|D 创建托盘，隐藏状态为真，定时恢复可见，隐藏时发送标记，恢复后确认回显，销毁、服务端退出、进程码 0|仅 Windows API 能力，未点托盘菜单。U 须分别实测支持环境与不支持时禁用隐藏、正常退出无残留|
|P12|W / U|BLOCKED / BLOCKED|manifest.log、build.log 双端 Release 和原生库校验，W 加载随附 DLL，Linux 仅交叉构建|无干净机离线首启、动态依赖、退出和许可闭包证据。无正式安装器|
|P13|W / U|BLOCKED / BLOCKED|D、C、N 与下表|首帧不等于可操作窗口，补冷启动、长稳态、真实 SFTP 并发和 Linux RSS/PSS|
|V14|W / U|PASS / BLOCKED|N TestV14 实际 KEX、HostKey、双向 Cipher/MAC 正反序及无交集分类，私钥和内存 Agent 的 RSA SHA-2 顺序与限制，拒绝时签名 0 次，主机变更拒绝|仅共享核心能力。HostKeyCallback 固定夹具公钥，首次信任提示未做。跳板需在第一段 channel 上 NewClientConn 并分别校验两段，未实跑|
|V15|W / U|PASS / BLOCKED|N TestV15、TestV17IndependentAuth 双 Transport 互断、文件认证拒绝不影响交互，双向故障后按 1,048,583 B 恢复，重验身份、源属性、临时长度、两端前缀、完整摘要与冲突|最小断线恢复。检查点仅内存，固定路径，SFTP Rename 在受控端以同目录硬链接排他提交新名。未证明已有文件原子替换、落盘、崩溃重启或并发路径替换防护。无法可靠核实时须停止|
|V16|W / U|PASS / BLOCKED|N TestV16 本地、远程、SOCKS5 固定 IPv4 CONNECT，双向 2 B，停止、拒绝、断线，EOF、4 个转发协程退出、监听重绑、远程取消|只连夹具，断线通过 Wait 后关闭。分区和强杀时远端释放依赖服务端检测，待验进程级退出|
|V17|W / U|BLOCKED / BLOCKED|local.log 随机会话凭据写读删除并确认不存在。N 独立认证与内存 Agent。C 的 OSC52 读返回空，clip.log 上游读写拒绝测试|写入默认为允许，显式 NoClipboardWrite 和 ClipboardDeny 必须保留。写拒绝测的是隔离测试剪贴板。未接系统 Agent、Linux Secret Service 或真实桌面 OSC 5522。须用隔离临时 Agent 补测，不接用户已有密钥|

## 性能基线

Windows 11 26200，Ryzen 9 9900X，来宾 12 逻辑处理器、34,337,206,272 B RAM，RTX 5070 驱动 32.0.16.1088，4096×2160 单屏。Release 关闭 CGO，trimpath、-s -w。工作集为进程约第 5 秒快照，CPU 按单逻辑核、约第 1.5 至 5 秒，包含同进程回环服务端。MiB 按 2²⁰ B，MB 按 10⁶ B。

|项目|本次实测|建议硬预算，须维护者批准|
|---|---|---|
|启动|5 次同机连续启动，进程创建前至观测到首帧回调 55、184、57、53、56 ms，中位 56 ms。缓存未清，约 10 ms 轮询|两端各 5 次冷启至可实际输入 ≤1 s，另列热缓存|
|空闲|工作集 77.02–78.25 MB。短采样 CPU 均 0%，受计时分辨率限制|稳定期工作集或 RSS ≤80 MB，60 s 单核平均 ≤1%|
|终端|1 个 83.19 MB、1.78%，20 个静置 84.32 MB、0%。混合切换与缩放阶段约 125.84 MB，采样时峰值 148.32 MB，单核 13.733%|单终端 ≤100 MB，20 个切换和输入 p95 ≤100 ms，不能以静置替代|
|表格|单表 83.36 MB，生成、排序与筛选约 8 ms，仅后台计算|10 万行滚动与并发传输时输入 p95 ≤100 ms，按可见行构造|
|生命周期|C 连续 100 次无视图终端创建、回显和关闭，强制 GC 后 5 个采样均 20 goroutine，HeapAlloc 0.91–0.93 MB|100 次后无遗留连接或持续增长，补 UI、句柄、原生堆和长测|
|传输|N 每方向 4,194,323 B，32 KiB 数据缓冲，回环 AES-128-GCM，上传 222.03、下载 185.80 MiB/s。只计成功复制，排除重连校验和提交。最终 SHA-256 均为 262f7852d00c254ba2a54bfc0b221b9071f62387b1cd5f9f55f66fa7c32ad601|≥10 GB 双向有界内存、故障后摘要一致。10 GB 与同条件 OpenSSH 90% 对照 NOT RUN，90% 仍为争取目标|
|产物|LAB/win/probe.exe 加 DLL 共 19,784,192 B，LAB/linux/probe 加 SO 共 19,345,839 B，均未压缩|安装包含运行库 ≤30 MB，实际安装包 NOT RUN|

## 风险和降级

先补 Ubuntu 桌面、实 PTY、IME 和拖放、跨屏与离线干净机，再评估分发和预算。保持双 Transport、主机信任、算法强制、重启校验和取消清理契约。产品重启须核验提交前后状态及目标归属，不能凭文件长度恢复。探针未提供密码、键盘交互、系统 Agent 或完整信任流程。托盘不支持时应禁止隐藏并完整关闭，远程拖出限制须明确批准。无充分证据说明需弃用框架。

## Reviewer 结论

网络 Worker `1f1ba01fade0612918c0fbe7` 为 gpt-6.3-astra high。原生 Reviewer `b2b41a4c9499ba57f6d5be47` 为 gpt-6.3-astra，针对 N 给出 PASS_WITH_NOTES。只读复核源码、日志、校验、吞吐与哈希，未独立执行 Go 测试。原十轮结果缺原始输出，Proxy 已对同一提交重跑并保留 repeat.log，10 轮 6.705 s、退出 0。冲突测试确认原目标保留，但未单独断言具体冲突错误码，不能据此宣称错误分类完整。

主探针原生 Reviewer `006c52faf56a2af553a9c782`（gpt-6.3-astra）对 `e82ed90b93eb4ca57069dfa44e460c9837318fd5` 给出 PASS_WITH_NOTES，支持 CONDITIONAL。独立核验 48/48 个资源包摘要、四个产物摘要、118 行主运行日志、9 个退出码、gofmt 和差异检查。两位复审均基于只读证据。已按意见收窄 P11 表述，不能确定回显抵达时窗口是否仍隐藏。手测停止单独列出。复审后仅补充报告与收尾证据，未变动探针源码。

## 交付

主探针与 N 在复审时均为干净的独立工作树，原仓库 master 已由维护者提交 Readme 至 `8150c356ddebc28f61b67cdaee329b4022d42d4c`，未改动该提交。AutoDev v0.3.0-preview 会话初始无主仓库，追加关联支持 preview --repo，desktop run 不接受该参数，维护者提交后再试仍失败。补验可从已有提交的 Hoptern 新会话先核对主仓库和授权，再测真实 Explorer 拖入与 IME。

D 所列 9 个子进程正常退出，C 服务端已释放，测试凭据删除并确认不存在，网络测试临时目录由 t.TempDir 回收。手测 `fcce7d13553d3bdd0a4e32fa` 从 15:43:44 至 15:56:36，原生 preview stop 后 Stopped=true、Exit=1，未记录 server drained，不能算正常退出。结束后检查自有 probe 进程数为 0，专用 drop 文件和目录已清理，临时授权撤销。便携 SDK、依赖与构建缓存、分片和两端产物已清理，原始测试日志留在会话，提交中仅规范化换行、行尾空白和清单路径。产物路径为测量时路径，可按 REPRO.md 重建。仅实验候选，未验收、未合并、未推送、未发布。等待维护者确认。
