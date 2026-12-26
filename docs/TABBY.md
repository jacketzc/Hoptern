# Import SSH profiles from Tabby

In **File → Import configuration**, open the local Tabby configuration or choose one `.yaml` or `.yml` file. You can also drop it onto **Connections**. The local shortcut reads `%APPDATA%\tabby\config.yaml` on Windows and `$XDG_CONFIG_HOME/tabby/config.yaml` (normally `~/.config/tabby/config.yaml`) on Linux. If automatic lookup fails, retry in the same window or select a YAML file up to 4 MiB. Canceling the picker returns to the import options.

Review the sessions, destination group and duplicate policy before selecting **Import**. The preview reads the source offline. Cancel leaves the profiles unchanged. The default destination is **Tabby**. Clear it to keep the source hierarchy at the root. For a repeated name in the same destination group, **Skip** keeps the existing profile or the first selected entry. **Rename copies** keeps both. **Overwrite** requires confirmation and a single unambiguous source per destination. It removes previous jumps and retires credentials when the identity, route or key path changes.

- The importer reads a single UTF-8 YAML document containing a `profiles` list. Only `type: ssh` entries are imported. The name defaults to the host. Invalid endpoints count as failed rows.
- A profile's `group` identifies an entry in `groups` by `id`. Hoptern follows `parentGroupId` to the root and also accepts `parent` and `parentId`. Empty or null references are ignored. All nonempty references on a group must agree. Conflicting references, missing or duplicate group IDs and cycles fail only the affected rows.
- **Skip** compares the full destination path and profile name. With the default settings, Hoptern imports both `Tabby/Alpha/Dev/api` and `Tabby/Beta/Dev/api`. A jump setting on `Alpha` triggers route review on first open only for sessions in `Alpha` and its subgroups.
- The supported fields in `options` are `host`, `port` (default 22), `user` and `auth`. The methods `password`, `publicKey`, `agent` and `keyboardInteractive` map to password, private key, SSH Agent and keyboard interactive. Missing usernames and missing or unknown methods require setup on first open.
- The preview counts `privateKeys` candidates without opening their paths. Choose local OpenSSH keys and assign one per session, or choose later. Confirm the key in the editor on first use. Only the chosen local path is saved.
- Ordinary sessions use Direct. Proxy or jump settings, including SSH defaults on a group or configuration, require an explicit choice of Direct or a saved jump host in the editor. Passwords, private key contents, passphrases, login scripts, forwarding, host trust and other settings are omitted. Verify the host fingerprint when connecting.
- The file must be a regular file up to 4 MiB with up to 4,096 profiles, 4,096 groups and 32 group levels. Encrypted configurations, YAML aliases, anchors, merges, duplicate fields and multiple documents are unsupported. A syntax error rejects the whole file.

The synthetic examples in [the YAML tests](../internal/tabby/yaml_test.go) illustrate the supported format.

## 从 Tabby 导入 SSH 会话

在**文件 → 导入配置**中打开本机 Tabby 配置，或手动选择一个 `.yaml` 或 `.yml` 文件。也可将文件拖入**连接**树。Windows 默认读取 `%APPDATA%\tabby\config.yaml`，Linux 读取 `$XDG_CONFIG_HOME/tabby/config.yaml`（通常为 `~/.config/tabby/config.yaml`）。查找失败时可在原窗口重试，或手动选择不超过 4 MiB 的 YAML 文件。取消文件选择后仍可继续操作。

预览离线读取源文件，取消不会更改档案。核对会话、目标分组和重复策略后再点**导入**。目标分组默认为 **Tabby**，清空后可在根目录还原层级。同一目标分组内重名时，默认**跳过**，保留已有档案或首个勾选项。**重命名副本**可同时保留多项。**覆盖**需要确认，每个目标只能对应一个明确的来源。覆盖会移除旧跳板，身份、路由或私钥路径变化时解除原凭据绑定。

- 支持含 `profiles` 列表的单个 UTF-8 YAML 文档，仅导入 `type: ssh`。名称缺省时使用主机名。地址无效的记录计入失败。
- 档案的 `group` 按 `id` 引用 `groups` 中的分组。Hoptern 沿 `parentGroupId` 追溯到根分组，也兼容 `parent` 和 `parentId`。空字符串和 `null` 会被忽略。同一分组的非空父组引用必须一致。引用冲突、分组 ID 缺失或重复、循环引用仅使相关记录导入失败。
- **跳过**按完整目标分组路径和档案名称判重。默认设置下，`Tabby/Alpha/Dev/api` 和 `Tabby/Beta/Dev/api` 均可导入。`Alpha` 上的跳板设置仅使该分组及其子组中的会话在首次打开时需要复核路由。
- 读取 `options` 下的 `host`、`port`（默认 22）、`user`、`auth`。`password`、`publicKey`、`agent`、`keyboardInteractive` 分别对应密码、私钥、SSH Agent 和交互式认证。缺少用户名、未指定或无法识别认证方式时，首次打开需补充。
- 预览只统计 `privateKeys` 候选数，不访问其中的路径。可重选本机 OpenSSH 私钥并为每个会话指定一个，或稍后选择。首次打开时在编辑器中确认。仅保存所选的本机路径。
- 普通会话默认直连。有代理或跳板设置（包括分组或配置中的 SSH 默认设置）的会话，须在编辑器中明确选择直连或已有跳板。忽略密码、私钥内容、口令、登录脚本、转发、主机信任及其他设置。连接时请核对主机指纹。
- 普通文件大小上限为 4 MiB，档案和分组各最多 4,096 项，分组最多 32 层。不支持加密配置、YAML 别名、锚点、合并、重复字段或多文档。语法错误会拒绝整个文件。

支持格式的合成示例见 [YAML 测试](../internal/tabby/yaml_test.go)。
