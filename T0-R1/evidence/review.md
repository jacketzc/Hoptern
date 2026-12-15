# T0-R1 独立复核与封包说明

独立复核人 Hooke（Codex gpt-6.3-astra，线程 01a278ed-40e8-74a3-8e83-208623c947d6）对提交 `30eae3ad69d893ed52ece74504179883b9e4416d`，父提交 `8150c356ddebc28f61b67cdaee329b4022d42d4c` 作出 **PASS，维持 CONDITIONAL**。这仅表示证据可供审核。

AutoDev v0.3.0-preview 的新会话已直接关联主仓库，但当前 API 无法启动其交互式 Proxy。旧控制线程的原生独立审查请求返回 “review target is not the checked-out version or base is not an ancestor”。未切换旧分支。改由单独的 Codex 复核线程对新提交做只读审阅，未获得 AutoDev 原生 Reviewer run 或裁决。若维护者要求原生签核，需在能运行该新会话 Proxy 的终端补做。

- 复核人核对指定 commit/parent、两棵历史快照的 tree、21 处替换锚点、源码与日志、人工事实、清理及 P0 判定。未独立运行程序、构建或桌面测试。
- 两项非阻断建议保留。隔离 Agent 清理依赖 Bash EXIT 陷阱，强制超时时可能遗留子进程。部分复测命令仅输出退出码，复跑必须核查每项退出状态和断言。此次 Agent 正常结束并确认专用 socket 消失。未试强杀。
- Proxy 先以新工作树的快照复建、复跑 Windows 和本机网络试验。另从上述精确候选导出 ZIP，重新解压，57 个文件与候选一致。禁用 Go 网络代理、复用校验后的模块缓存，重建 probe.exe、measure.exe、r1.exe、net.test.exe，SHA-256 与 [machine.log](machine.log) 完全相同。解压副本的首轮网络全套和 R1 三项增量分别用时 1.037 s、1.094 s，退出均为 0。未将此视为全新机器的首次启动。
- 复核后只补说明、复核记录和 SHA256SUMS。文件清单覆盖包内除其自身外的文件。ZIP 单独提供 SHA-256。上述审查不包含封包动作。
