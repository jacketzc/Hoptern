# Hoptern T0-R1 增量补验报告

**CONDITIONAL**。Windows 11 的原生终端与实际 ConPTY、双栏拖入、独立传输和清理取得新证据。Ubuntu 24.04 桌面、完整 TUI 交互及两端干净机分发等 P0 仍缺证据。未发现足以单独判 NO-GO 的基础缺陷。**本次仅完成 T0，未执行 T1–T6**。未合并、推送、发布或批准延期。

## 候选与环境

- 2026-12-15 本地 Windows 11 x64 VM，10.0.26200，12 逻辑处理器，Ryzen 9 9900X，约 32 GiB RAM，RTX 5070 驱动 32.0.16.1088，单活动屏 4096×2160，MyGo scale 2.00。详见 [machine.log](evidence/machine.log)。Go 1.27.5、MyGo/Terminal v1.0.0-beta.13、Ghostty befcdfd2c3a1、x/crypto v0.57.0、pkg/sftp v1.13.10 均未更换。
- 从 Hoptern 本地 master 的 8150c356ddebc28f61b67cdaee329b4022d42d4c 启动 AutoDev 新会话 8898de2c46512e55e677f330，启动时直接关联主仓库。API 终端不能提供新交互式 Proxy 所需的 TTY，原控制线程继续在新会话隔离工作树的 T0-R1 目录取证。未以事后仓库参数恢复桌面通道。真实键鼠由维护者操作，应用自行记录回调，未注入系统事件。
- 旧会话 4f8a79b4aa86183848090c1a 的 [主快照](first/ui/T0-REPORT.md) 包含源码 be737ccd、增加 Windows 测试和行尾规则的 012c3d2d、增加报告与证据的 e82ed90b、仅补报告和停止日志的最终 ad7d1312。[网络快照](first/network/netprobe/README.md) 来自独立提交 a5747c9e。完整 commit、tree、parent 在 machine.log。分别核对 22 和 9 个 Git blob，首轮 Release 两端重建与原摘要完全相同。快照入口及目录映射见 [REPRO.md](REPRO.md)。
- R1 只在临时副本中应用 [prepare.ps1](extra/prepare.ps1)。r1.exe 是人工与 PTY 版，measure.exe 增加 Vim 和稳定期模式，反向差异 [manual.patch](extra/manual.patch) 已验证可还原 r1.exe。依赖来源及许可见 [历史清单](first/ui/evidence/manifest.log) 和 REPRO.md。继续建议锁为复测组合，不据此锁定正式产品。

## 17 项门禁

以下每行结果只针对所列最小能力。共享核心只在 Windows 回环实跑。Ubuntu 一栏 BLOCKED 表示缺少获准的 Ubuntu 24.04 x86_64 环境，均须按 [复现步骤](REPRO.md) 在目标平台重测。日志路径相对本报告。P08 为 P1，P11 是 P0 能力判定。

|门禁|Windows|Ubuntu|共享核心与复用范围|复现 / 相对证据|限制与补验|
|---|---|---|---|---|---|
|P01|PASS|BLOCKED|首轮 SSH 回显和 Ctrl+C 已重跑，R1 新增 ConPTY 实体|r1 -mode pty，[pty](evidence/pty.log)、[输入](evidence/human.log)、[回环](evidence/baseline.log)|初始、改窗、125% UI、18pt 后客户端与 stty 行×列依次 36×128、30×108、24×90、13×47。控制键实测在回显通道，ConPTY 仅执行固定命令，不宣称交互 shell 全通过|
|P02|BLOCKED|BLOCKED|新增真实 Vim 进入和退出|measure -mode vim，[性能与回调](evidence/perf.log)|读取四次 Vim 标记，后四次只见退出标记，进程码 0。未实测 htop、tmux、颜色、鼠标、滚动和全屏粘贴|
|P03|BLOCKED|BLOCKED|复用轻载，新增 20 路每 200 ms 输出、视图切换和关闭一条 channel 后存活|cycle 及 manual，[perf](evidence/perf.log)、[human](evidence/human.log)|20/20 收到 tick10 与标记。程序切换视图并发送标记，人工输入晚于限时输出。须补持续输出同时实际输入、用户关闭视图和延迟统计|
|P04|PASS|BLOCKED|新增维护者实测，英文和非 ASCII 输入、Ctrl+C 回调|manual，[human](evidence/human.log)、[人工记录](evidence/observations.md)|本屏候选框、焦点、中文、茶杯 Emoji 和复制粘贴正常。未记录文本，不据字节数推断输入内容。混合 DPI 另列|
|P05|PASS|BLOCKED|首轮虚拟化复用，新增筛选后实际数据切片、滚动及首尾项创建|cycle、TestEnumeration，[perf](evidence/perf.log)、[平台](evidence/platform.log)|10 万行跳到 50000，缩至 1 万后跳到 9999 再回 0，创建 item-099999、item-090000，累计 156 个单元格。实枚举 2048 个文件 2.5011 ms。未测 SFTP 十万目录的帧时间|
|P06|BLOCKED|BLOCKED|新增双栏多选、分隔和内部子目录命中|manual，[human](evidence/human.log)|内部收到 2 行，分隔宽 420 到 291。仅复制意图，未证明跨文件系统内容复制与校验|
|P07|PASS|BLOCKED|新增真实 Explorer 拖入文件和目录|manual，[human](evidence/human.log)、[源核查](evidence/cleanup.log)|100% 两次、125% 一次，child 区路径匹配两个夹具，人工见 drop 2。两源内容保留。只证明子目录区域接收，未执行上传或通用树节点命中|
|P08|DEFERRED|BLOCKED|复用固定版 FileData 仅提供已有路径的限制|[首轮 P08](first/ui/T0-REPORT.md)、模块 docs/ui/drag-and-drop.md|未提供虚拟文件承诺，直接拖出 NOT RUN。建议显式下载，延期尚未批准，无占位文件|
|P09|BLOCKED|BLOCKED|新增人工主题观测及程序切换|manual、cycle，[人工记录](evidence/observations.md)、[perf](evidence/perf.log)|人工未见异常，程序调用深、浅、继承。未确认真实系统主题改变和全控件逐项一致性|
|P10|BLOCKED|BLOCKED|新增各 UI 档位调用、18pt PTY 实测和两档拖放|cycle、pty、manual，[perf](evidence/perf.log)、[pty](evidence/pty.log)|系统仅 200%，未获 8/32pt 端点实测、全部指针及候选位置证据，混合 DPI 跨屏缺第二屏|
|P11|PASS|BLOCKED|复用并复跑 Windows API 能力|cycle，[perf](evidence/perf.log)|隐藏时发送，恢复后确认回显，正常退出。无托盘桌面需要单独验证禁用隐藏和清理|
|P12|BLOCKED|BLOCKED|新增双端构建比对、PE/ELF 静态导入与 Windows 已载 DLL|[machine](evidence/machine.log)、[imports](evidence/imports.log)、[perf](evidence/perf.log)|无干净环境断网启动，Linux 只交叉构建。须核对运行时动态库、许可闭包及正常退出|
|P13|BLOCKED|BLOCKED|新增 61 秒稳定期、100 次句柄、并发压力|[measure.ps1](extra/measure.ps1)、[perf](evidence/perf.log)、[handles](evidence/handles.log)|缺冷启动到可输入及延迟分位，见下表|
|V14|PASS|BLOCKED|复用并重跑五组顺序、拒绝、实际签名和主机变化|TestV14，[network](evidence/network.log)|私钥及内存 Agent，签名无交集时 0 次签名。未实跑跳板、首次信任提示或平台签名约束|
|V15|PASS|BLOCKED|重跑独立 Transport、双向失联重连和 SHA-256，新增读不出前缀时拒绝|TestV15、TestUnknownPrefix，[network](evidence/network.log)、[增量](evidence/inc.log)|两个方向分别注入源或暂存 ReadAt 错误，均拒绝，原目标和暂存内容不变。受控硬链接排他提交，仅内存检查点，非重启或已有目标原子替换证明|
|V16|PASS|BLOCKED|重跑三种转发，新增活动时请求测试进程退出|TestV16、TestProcessExit，[增量](evidence/inc.log)、[网络](evidence/network.log)|Local、Remote、固定 SOCKS5 分别独立子进程，收到 EXIT 后四协程退出、两端 EOF、子进程码 0，父进程重绑双端。受控远端和客户端同子进程，非网络分区或服务端强杀证明|
|V17|BLOCKED|BLOCKED|重跑 Windows 会话凭据和独立认证，新增隔离 Agent、窗口拒绝策略和人工粘贴|TestSessionItem、TestIsolatedAgent、policy2，[平台](evidence/platform.log)、[增量](evidence/inc.log)、[窗口](evidence/policy.log)|Git for Windows 独立 OpenSSH Agent 完成随机签名、删除及 socket 消失。非 Windows 系统服务或应用端 Agent 登录。OSC52 见下文，OSC5522、Linux Secret Service 未验|

## 性能与异常

- [测量数据](evidence/perf.log) 为 Release、Windows 进程工作集、单逻辑核 CPU。空窗第 5.008 至 66.023 秒，CPU 0.0512%，工作集 77,819,904 到 77,754,368 B。首帧回调观测 Vim 131、cycle 133、stable 100 ms，缓存未清，均不能当作冷启动到实际可输入。人工第一次输入含人的等待，不计入启动时间。
- cycle 第 2.027 秒 103,792,640 B，采样最高 122,347,520 B。第 4.512 秒另启进程运行 TestV15 12 轮，期间 UI 完成过滤和滚动，均退出 0。进程间并发不能证明同进程传输延迟。独立终端关闭 100 次，GC 后每 20 次句柄 170、178、186、188、188，起点 158，goroutine 为 13。仅末段持平，不能排除长期增长。
- 4,194,323 B 文件按 1,048,583 B 处恢复，32 KiB 缓冲，回环 AES-128-GCM，上传 199.67、下载 128.56 MiB/s，仅计成功复制。10 GB、同条件 OpenSSH 90% 对照 NOT RUN，需授权目标、相同磁盘和算法、双向故障与完整哈希。100 次带视图长稳测试 NOT RUN。
- R1 主测量程序与原生库合计 Windows 19,822,592 B，Linux 19,382,703 B。是未压缩探针体积，未制正式安装包。建议维持待批预算，冷启至可输入 ≤1 s，安装包 ≤30 MB，空闲 ≤80 MB、单终端 ≤100 MB、60 s 单核 ≤1%，20 终端和十万行切换输入 p95 ≤100 ms，生命周期无持续资源增长。均须维护者批准。
- 首轮外部停止码 1 见 [首轮日志](first/ui/evidence/native.log)。本轮首次 [隐藏启动](evidence/manual.log) 无可见窗口，主动停止码 -1。后续 [人工预览](evidence/human.log) 正常退出 0 并排空服务端。首个 [策略测试](evidence/policy-first.log) 从渲染文本寻找 ST 结尾，无法确认响应，退出 2。改在实际 Conn.Write 比较完整协议字节，确认为 BEL 结尾空响应，剪贴板序号不变，退出 0。窗口测试用 Terminal.Feed 提交受控 OSC52，未读取系统剪贴板内容。平台单测用隔离剪贴板，两者分列。
- [清理记录](evidence/cleanup.log) 记录受控文件、探针进程和策略程序摘要。临时凭据已确认删除，系统 Agent 测试仅使用全新独立 socket。网络测试使用 t.TempDir。原始输入内容、密钥、用户配置与二进制不随包交付。

## 停止

[独立复核和封包记录](evidence/review.md) 载明审阅提交、两项建议和复跑范围。独立 Codex 复核支持 CONDITIONAL，AutoDev 原生 Reviewer 因会话检出版本不符未能启动。仅技术建议，等待维护者审核。
