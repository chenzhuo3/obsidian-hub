# Obsidian Hub（Syncthing + MCP）规格与测试标准

- 版本：v1.2（吸收 DSH 评审报告 docs/REVIEW-v1.1.md 的 P0/P1 修订；AI 记忆与富文档纳入一期，维护者 2026-12-31 15:14 确认）
- 日期：2026-12-31
- 状态：未部署；本文只定义规格与验收标准，不授权直接改服务器
- 首台部署：Google Cloud e2-micro（us-west1-b）；谷歌云只是第一台中枢，以后可替换。地址一律用 Tailscale MagicDNS 名 `obsidian-hub` 与安装时探测的 `HUB_TS_IP`，规格与测试不写死任何机器 IP
- 核心约束：不花钱；密码笔记不上云；不改现有网络/防火墙配置；Agent 可通过 MCP 调用；整套可轻松迁移到其他云或家里小主机

## 1. 目标与非目标

### 1.1 目标

1. Windows 电脑、安卓手机、谷歌云三方通过 Syncthing 同步同一 Obsidian 库的普通笔记与必要附件。
2. 谷歌云作为常开中枢：电脑关机时，Muse 与其他 Agent 仍可读取最后同步版本；Agent 写入在电脑上线后自动同步回去。
3. 在谷歌云提供只走 Tailscale 的 Obsidian MCP 服务，供 Muse、Codex、OpenCode、Claude Code、Cursor 等 Agent 调用。
4. 密码笔记、插件密钥、窗口状态不离开电脑本地。
5. 提供删除/覆盖恢复、Git 快照备份、审计日志、健康检查与可迁移方案。
6. 不新增公网监听端口，不修改 GCP 防火墙，不影响现有网关、看板、sing-box、网站。
7. 代码、部署脚本、配置模板与文档全部进 Git 仓库；换中枢机器时一条命令迁移，电脑、手机、Agent 使用方式不变。
8. AI 记忆纳入一期：各 Agent 私有记忆与共享记忆以 Markdown 形式存于库内 `AI/记忆/`，经 MCP 受控读写（见 §4.6）。
9. 富文档纳入一期：Agent 生成的 Mermaid、Charts、Tasks、Dataview 内容按 §4.7 约定写入并验收。

### 1.2 非目标

1. 不替代密码管理器；密码仍应迁往 Bitwarden/KeePass。
2. 不做多人协作、公开分享、网页版 Obsidian。
3. 不保证两台设备同时编辑同一篇笔记时自动合并；冲突必须保留副本并显式报告。
4. 不把 Git 快照自动推回同步库；快照只作备份与人工恢复。
5. 第一期不处理超大附件的按需下载；超限附件默认排除或拒绝 Agent 写入。

## 2. 总体架构

```text
Windows Obsidian ── Syncthing/Tailscale ──┐
                                          ├── GCP Syncthing 中枢 ── /srv/obsidian/vault
Android Obsidian ── Syncthing/Tailscale ──┘              │
                                                         ├── Obsidian MCP（Tailscale + Bearer）
                                                         ├── Git 快照（本地仓库，只备份）
                                                         └── 健康检查 / 审计日志
Muse / Codex / OpenCode ─────────────── MCP/Tailscale ──┘
```

### 2.1 组件

| 组件 | 选型 | 运行位置 | 说明 |
|---|---|---|---|
| 同步 | Syncthing 官方稳定版 | GCP、Windows、Android | Android 使用 Syncthing-Fork |
| MCP | 自研轻量 Go 单二进制 | GCP | Streamable HTTP；不依赖 Node/Python 运行时常驻 |
| 快照 | Git + systemd timer | GCP | 独立工作树，本地仓库，不推 GitHub |
| 网络 | Tailscale | 全部设备 | Syncthing 与 MCP 只绑 Tailscale 地址 |
| 进程管理 | systemd | GCP | 开机自启、失败重启、资源限额 |
| 日志 | journald + 审计文件 | GCP | 不记录笔记正文与令牌 |

### 2.2 GCP 目录与权限

```text
/srv/obsidian/
├── vault/                 # Syncthing 同步副本
│   └── .stversions/       # Syncthing 版本保留（固定位置：vault/.stversions）
├── snapshots/             # Git 快照工作树与仓库
├── state/                 # MCP 幂等记录、索引缓存
└── audit/                 # MCP 审计日志
/etc/obsidian-hub/
├── config.yaml            # 非秘密配置
└── secrets.env            # 令牌与 Syncthing API Key，root:obsidian 0640
/usr/local/bin/obsidian-mcp
```

- 专用系统用户：`obsidian`，无登录 Shell、无 sudo。
- `vault`、`snapshots`、`state`、`audit` 归 `obsidian:obsidian`，目录 `0750`，普通文件默认 `0640`。
- MCP 与 Syncthing 均以 `obsidian` 用户运行；不得以 root 运行。
- 秘密文件不得进入 Git 快照、日志、聊天、记忆文件。

### 2.3 网络与端口

| 服务 | 监听 | 可见范围 | 认证 |
|---|---|---|---|
| Syncthing 同步 | `<HUB_TS_IP>:22000/tcp` | Tailscale 内网 | Syncthing 设备证书互认 |
| Syncthing GUI/API | `127.0.0.1:8384/tcp` | GCP 本机 | API Key；人工管理走 SSH 隧道 |
| Obsidian MCP | `<HUB_TS_IP>:27125/tcp`（Agent 用 `http://obsidian-hub:27125/mcp`） | Tailscale 内网 | Bearer Token |
| MCP 健康检查 | 同 MCP 的 `/healthz` | Tailscale 内网 | 强制 Bearer 令牌；返回状态 JSON 不含正文 |

硬性要求：

- Syncthing 关闭 Global Discovery、Relays、NAT Traversal、Local Discovery（`globalAnnounceEnabled=false`、`localAnnounceEnabled=false`、`relaysEnabled=false`、`natEnabled=false`）；`listenAddresses` 仅 `tcp://<HUB_TS_IP>:22000`，设备地址写为对方 Tailscale 地址；TCP 与 UDP 均不得监听公网。
- Tailscale ACL 只允许批准设备访问 22000/27125；非授权节点与公网均不可达。
- systemd 单元 `After=tailscaled.service`；Tailscale 未启动或 IP 与预期不一致时启动失败并告警，绝不改绑 `0.0.0.0`/公网。
- MCP 不得监听 `0.0.0.0`、公网 IP 或 IPv6 公网地址。
- 不新增 GCP 防火墙规则；不改现有 nginx、sing-box、网关端口。
- Tailscale 地址变化时服务必须启动失败并报警，不得自动改绑公网地址。

### 2.4 代码仓库与可迁移性

1. 独立代码仓库（建议名 `obsidian-hub`，私有），与笔记仓库 `obsidian-vault` 分开；代码仓库只放源码、部署脚本、systemd 模板、配置模板、规格与迁移文档，永不放笔记数据与秘密。
2. 代码、数据、秘密三分离：代码在仓库，数据在 `DATA_ROOT`（默认 `/srv/obsidian`），秘密在 `/etc/obsidian-hub/secrets.env`。
3. 云厂商无关：不调用云厂商 API，不依赖云厂商元数据、专有磁盘快照或网络；新机只需 Debian/Ubuntu + systemd + Tailscale。
4. 地址稳定：Agent 使用 Tailscale MagicDNS 名 `obsidian-hub`；换机器时新节点接管此名，Agent 配置不改。Tailscale IP 安装时自动探测，代码与配置模板不写死谷歌云地址。
5. 一键迁移：`scripts/migrate.sh` 完成停写、最终同步确认、打包、传输、新机恢复、安装与健康检查；秘密单独安全转移。
6. 身份可带走：Syncthing 设备证书随身份包迁移，电脑/手机不重新配对，只更新中枢设备地址。
7. 升级可回滚：`/opt/obsidian-hub/releases/<版本>` + `current` 软链切换；回滚不动数据目录；旧机数据迁移后保留一周。

## 3. 同步规格

### 3.1 Folder 配置

- Folder ID：`obsidian-vault`
- Folder Label：`Obsidian Vault`
- 类型：三方均为 `Send & Receive`
- 文件系统监听：开启；Watcher Delay 10 秒
- 全量重扫：3600 秒
- 忽略权限：GCP 与 Android 开启；Windows 按实测决定并记录
- Introducer：全部关闭
- Auto Accept：全部关闭；新设备必须人工确认
- Max Conflicts：10；禁止设为 0
- 版本保留：GCP 开启 Staggered，保留最长 365 天；电脑开启 Staggered 或 Trash Can；手机可关闭以省空间

### 3.2 必须排除的内容

每台设备的 `.stignore` 必须包含等价规则。`.stignore` 本身不同步，必须逐台设置并验收。

```gitignore
// 密码与秘密：密码目录实际名为「密钥」（DSH 评审核对，当前为空；
// 但历史最近文件曾出现密码/API 密钥类笔记路径，上线前必须确认去向）
密钥
密钥/**
(?i)**/*密码*
(?i)**/*口令*
(?i)**/*password*
(?i)**/*passwd*
(?i)**/*secret*
(?i)**/*token*
(?i)**/*credential*
.git/**
id_rsa*
id_ed25519*
.env
*.key
*.pem
*.p12
*.pfx
*.kdbx
*.ovpn
*.age
*.gpg

// Obsidian 易冲突状态与插件秘密
.obsidian/workspace.json
.obsidian/workspace-mobile.json
.obsidian/cache
.obsidian/plugins/*/data.json

// 同步与系统临时文件
.stversions
.trash
*.tmp
*~
(?d).DS_Store
(?d)Thumbs.db
(?d)desktop.ini
```

说明：

- 上述通配规则可能误伤普通笔记，正式启用前必须在每台设备用真实文件名清单逐台干跑，输出「命中排除/未命中」记录并逐项确认误伤；大小写不敏感修饰符按部署的 Syncthing 版本实测。宁可按确切密码目录排除，不可漏排。
- 历史密码/API 密钥类笔记去向未确认前不得上线；目录为空不能作为安全结论。
- 若密码散落在普通笔记中，本方案不得上线；必须先把密码移出同步库或迁往密码管理器。
- `.obsidian` 其余配置是否同步由 维护者 决定；默认同步主题、快捷键、插件清单与插件本体，不同步插件 `data.json`。后果：各端插件设置（Tasks/Dataview/Templater/Charts/QuickAdd/Excalidraw 等）需分别配置，默认语法不受影响；插件更新会覆盖本地汉化，更新后按知识库约定恢复。含 AI Provider 配置的 `data.json` 继续排除。
- 单文件同步上限 100MB，执行层：MCP 写入端拒绝超限文件；同步侧超限附件目录单独排除并记录；无法底层执行的部份列为人工控制项并在健康检查报告。

### 3.3 同步语义

1. 任一设备新建、修改、重命名、删除普通笔记后，其他在线设备应在 60 秒内达到一致；离线设备上线后自动补齐。
2. 删除会传播；GCP 版本保留必须能恢复删除前版本。
3. 两台设备离线同时修改同一文件时，必须生成 `*.sync-conflict-*` 副本，不得静默丢失任一版本。
4. MCP 哈希校验只保证不覆盖 MCP 当前可见的已变化文件；离线端并发修改以 Syncthing 冲突副本兜底，必须通过 `obsidian_status`/`obsidian_list_conflicts` 报告，不得宣称无冲突。
5. 同步未完成、设备离线、存在冲突文件时，MCP 健康状态必须如实报告，不得宣称“已同步”。

## 4. MCP 服务规格

### 4.1 传输与认证

- 协议：MCP Streamable HTTP，端点 `http://obsidian-hub:27125/mcp`；协议版本在实现中固定声明（如 `2025-06-18` 或所用 SDK 版本），处理 `Mcp-Session-Id`、`MCP-Protocol-Version`、`notifications/initialized`（202）、`Accept` 与 Origin 校验；不支持的 GET SSE/DELETE 返回 405；错误为标准 JSON-RPC 格式
- 认证：`Authorization: Bearer <token>`；令牌至少 32 字节随机数，只存 GCP 秘密文件与 Agent 的安全配置中
- 无令牌、错令牌、过期令牌一律返回 401；错误响应不得泄露路径是否存在
- 请求体上限 4MB；单次响应上限 8MB；超时 30 秒
- 支持 `initialize`、`tools/list`、`tools/call`、`ping`；协议版本协商失败时返回标准 MCP 错误
- 每个 Agent 使用独立令牌与 `agent_id`，带 scope（read/write/delete 与可选路径白名单）、过期与吊销；常量时间比较；401 带 `WWW-Authenticate`；日志只记 agent_id/令牌前缀。每 Agent 并发上限与按文件锁、请求超时覆盖搜索。错误码表：`NOT_FOUND`、`CONFLICT`、`INVALID_PATH`、`FORBIDDEN`、`PAYLOAD_TOO_LARGE`、`AMBIGUOUS_TARGET`、`IDEMPOTENCY_CONFLICT`、`UNSUPPORTED_FILE_TYPE`；每工具提供正式 JSON Schema

### 4.2 路径与权限模型

1. 所有路径均为库内相对路径，使用 `/` 分隔；拒绝绝对路径、`..`、空路径、NUL 字节。
2. 解析符号链接后仍必须位于 `/srv/obsidian/vault` 内；指向库外的符号链接一律拒绝读写。
3. 默认拒绝：`.obsidian/**`、`.stversions/**`、`.trash/**`、密码排除规则命中的路径、秘密文件扩展名。
4. 默认可读可写：`.md`、`.txt`；`.canvas`、`.excalidraw.md`、二进制附件默认拒绝写入（附件只读元数据）；其他扩展名默认拒绝或只读。编码 UTF-8 无 BOM、换行 LF，非法 UTF-8 拒绝；路径 Unicode NFC；拒绝 Windows 保留名（CON/PRN/AUX/NUL/COM1..9/LPT1..9）、结尾点/空格、仅大小写不同的文件名。
5. 删除默认禁用；只有令牌具备 `delete` 权限且请求带 `confirm: true` 与正确 `expected_sha256` 时才允许。
6. 覆盖、补丁、移动、删除必须带 `expected_sha256`；哈希不一致返回 `CONFLICT`，不得强写。
7. 新建与追加支持 `idempotency_key`，采用持久化意图/WAL：记录文件、request_hash、old_sha、new_sha、idempotency_key，启动时按 new_sha 对账确定性完成/回滚；同一 Agent、同一键、同一请求重复调用只生效一次并返回同一结果；同键不同请求返回 `IDEMPOTENCY_CONFLICT`。崩溃窗口语义以 MCP-22 三个 kill 点测试为准。

### 4.3 工具清单

| 工具 | 作用 | 关键输入 | 关键输出 |
|---|---|---|---|
| `obsidian_status` | 同步与服务状态 | 无 | 设备在线、待同步数、冲突数、最后同步时间 |
| `obsidian_list_notes` | 列目录 | `path`, `recursive`, `limit`, `cursor` | 条目、类型、大小、修改时间 |
| `obsidian_read_note` | 读笔记 | `path`, 可选 `heading` | 正文、Frontmatter、标签、SHA-256 |
| `obsidian_search` | 全文/结构化搜索 | `query`, `tag`, `path_prefix`, `limit`, `cursor` | 路径、命中片段、分数 |
| `obsidian_recent` | 最近修改 | `limit` | 路径、修改时间、大小 |
| `obsidian_backlinks` | 反向链接 | `path` | 引用该笔记的路径与上下文 |
| `obsidian_tags` | 标签统计 | 可选 `prefix` | 标签与计数 |
| `obsidian_create_note` | 新建 | `path`, `content`, `idempotency_key` | 路径、新 SHA-256 |
| `obsidian_append_note` | 追加 | `path`, `content`, `expected_sha256`, `idempotency_key` | 新 SHA-256 |
| `obsidian_patch_note` | 按标题/块/Frontmatter 修改 | `path`, `target`, `operation`, `content`, `expected_sha256` | 新 SHA-256、变更摘要 |
| `obsidian_replace_text` | 精确替换 | `path`, `old_text`, `new_text`, `expected_sha256` | 替换次数、新 SHA-256 |
| `obsidian_move_note` | 移动/重命名并更新链接 | `from`, `to`, `expected_sha256` | 新路径、更新链接数 |
| `obsidian_delete_note` | 删除 | `path`, `expected_sha256`, `confirm` | 删除结果、版本保留位置 |
| `obsidian_list_conflicts` | 列冲突副本 | 无 | 冲突文件与原文件对应关系 |
| `obsidian_validate_note` | 只读校验 | `path` 或 `content` | frontmatter 可解析、围栏闭合、Mermaid/Tasks 格式、未解析链接、大小等校验结果 |

### 4.4 写入原子性与并发

1. 所有写入先写同目录临时文件，`fsync` 后原子重命名；进程在写入中被杀不得留下半截正文。
2. 同一文件并发写请求串行化；后到请求必须重新校验 `expected_sha256`。
3. 移动笔记时，链接更新与文件移动视为一个操作；`[[note#heading]]`、`[[note#^block]]`、alias、嵌入、Markdown 链接按约定更新，模糊链接不改写并报告，代码块内伪链接不改写；中途失败必须回滚到操作前状态或报告可恢复状态。补丁语义：代码围栏/行内代码中的 `#` 不是标题；重复标题拒绝并报 `AMBIGUOUS_TARGET`；Frontmatter 保留顺序/注释或明确规范化。
4. 每次成功写入返回新 SHA-256；Agent 后续修改必须使用新哈希。
5. 审计日志记录时间、Agent、工具、路径、结果、旧/新哈希；不记录正文、令牌、密码。

### 4.5 搜索与索引

- 支持中文、英文、标签、Frontmatter 字段、路径前缀搜索；中文按子串/ngram 命中，大小写/全半角归一策略在实现中固定；只索引白名单文本扩展名，跳过 `.obsidian`、`.stversions`、排除路径与二进制，片段不得来自秘密命中文件。
- 索引存 `/srv/obsidian/state/`（不进同步与快照），用磁盘索引（如 SQLite trigram），不得把全量倒排索引放内存；索引损坏自动重建，重建期间状态报 `indexing`。
- 文件写入中枢 vault 后 15 秒内搜索结果必须反映新内容（MCP 自身写入即时失效索引）；不得返回过期结果冒充最新。
- 搜索结果分页稳定：游标绑定索引版本，同一查询翻页不得重复或漏项；游标失效时明确报错。

### 4.6 AI 记忆（一期）

- 目录模型：`AI/记忆/agents/<agent_id>/` 为各 Agent 私有记忆，`AI/记忆/shared/` 为共享记忆；均为普通 Markdown，随同步到达电脑与手机。
- Frontmatter 约定字段：`agent_id`、`created`、`updated`（Asia/Shanghai 时间）、`tags`、`source`；写入经 `obsidian_validate_note` 校验后落盘并返回 SHA-256。
- 权限：每 Agent 令牌 scope 限定只能写自己目录与 `shared/`；只读令牌不得写删；越权拒绝并审计，错误不泄露路径是否存在。
- 并发：两 Agent 并发追加同一记忆文件，一个成功、另一个 `CONFLICT` 后可重试；无静默覆盖/拼接。
- 秘密防护：记忆内容疑似 token/私钥文本时阻断并告警；不进入 Git 快照对象库与日志；报告只含文件名。

### 4.7 富文档（一期）

- 可写内容：基础 Markdown、Obsidian 扩展语法、Mermaid 围栏、Tasks 任务行、Charts `chart` 块、Dataview 查询块；写入流程「校验 → 写入 → 返回 SHA-256」。
- 时间语义：AI 生成「今天/明天」一律用 `Asia/Shanghai`；`obsidian_status` 返回服务器时间与时区。Tasks 完成日期由 AI 显式写出或客户端勾选处理，约定在实现简报中定死。
- 渲染验收：部署后在 Windows 与 Android Obsidian 阅读视图实际打开确认 Mermaid/Charts/Tasks/Dataview 渲染并截图；仅文本哈希不算通过。

## 5. Git 快照规格

1. systemd timer 每小时运行一次；无变化不产生空提交。
2. 快照源为 `/srv/obsidian/vault`，目标为独立目录 `/srv/obsidian/snapshots`；排除 `.git`、`vault/.stversions`、`.trash`、`.obsidian/plugins/*/data.json`、`.obsidian/workspace*.json`、`.obsidian/cache`、临时文件与秘密规则命中文件，排除列表与 `.stignore` 对齐。定时器防重入（flock），记录最近成功/失败时间供健康检查读取；规定保留/GC 策略。
3. 秘密扫描必须在 `git add` 之前扫描工作树：私钥头、常见 Token 格式、密码文件名；命中则中止并报警，只报告文件名，不输出疑似秘密内容；任何秘密 blob 不得进入 `.git/objects`。
4. 快照仓库存中枢本地、不配置远程、不自动推送；另每日把快照加密（如 age/GPG 或 git bundle + 加密）复制到异地（Windows 或其他存储）并验证可恢复，备份包不含秘密文件。
5. 恢复必须人工执行：停 MCP → 暂停/停止中枢 Syncthing 文件夹 → 各客户端暂停同步或退出 Obsidian → 临时目录检出核对哈希 → 替换 vault 并保留现场副本 → 重启中枢 Syncthing 与 MCP → 客户端上线核对。只恢复单文件时客户端不得同时写入。
6. 快照目录与同步库合计磁盘占用设告警阈值；磁盘使用率超过 80% 时报警，超过 90% 时暂停快照并报告（暂停快照不影响同步、不删除数据）。出口流量与磁盘纳入监控，超限只告警不自动删除笔记。

## 6. 资源与性能预算

GCP 为 e2-micro：2 vCPU、1GB 内存、30GB 磁盘，且已运行网关、看板、sing-box 与网站。

| 指标 | 预算 |
|---|---|
| Syncthing 常驻内存 | ≤ 180MB |
| MCP 常驻内存 | ≤ 120MB |
| 两者合计常驻 | ≤ 300MB |
| MCP 空闲 CPU | 5 分钟平均 ≤ 2% |
| 单篇笔记读取 P95 | ≤ 300ms（内网） |
| 5000 篇笔记全文搜索 P95 | ≤ 2 秒 |
| 小笔记同步延迟 | 在线设备间 P95 ≤ 60 秒 |
| 日志保留 | 审计 90 天；服务日志由 journald 限额轮转 |

超预算时先优化索引与缓存；不得靠关闭现有网关/看板/sing-box 达标。

## 7. 监控、告警与迁移

1. 健康检查每 5 分钟执行：Syncthing 进程、MCP 进程、监听地址、磁盘、最近同步时间、冲突文件数；`/healthz` 强制令牌，返回 `200 ok`/`503 degraded` JSON（syncthing、mcp、bound_addr、tailscale_ip_ok、last_sync_at、pending_items、conflicts、disk_pct），未知值明确表达。告警带去重/冷静期防邮件风暴。
2. 以下情况主动报告：服务连续失败 3 次、设备离线超过 24 小时、冲突文件新增、磁盘超过阈值、快照连续失败 2 次。
3. 重要告警按既有规则走邮箱；日常状态只在聊天报告。
4. 迁移包必须包含：Syncthing 配置与设备身份、MCP 二进制与非秘密配置、笔记副本、Git 快照、systemd 单元、恢复说明；秘密单独安全转移，不进普通压缩包。
5. 谷歌云额度 2027-03-27 到期；最迟 2027-03-20 前完成迁移决策与演练。迁移手册见仓库 `docs/MIGRATION.md`，每季度或换云前演练一次。

## 8. 上线步骤

1. **只读盘点**：确认库路径、总大小、文件数、附件大小、密码目录、现有同步方式；先完整备份本地库。
2. **测试库先行**：用新建测试库完成 GCP、电脑、手机三方配对与全部验收测试。
3. **正式库接入**：先在电脑设好 `.stignore` 并干跑确认排除清单，再共享正式库；首次同步期间不编辑笔记。
4. **MCP 接入**：先只读令牌验收，再开写入权限；删除权限最后单独开启。
5. **快照与告警**：快照、恢复演练、健康检查全部通过后才宣布连通。
6. **回滚**：任一步失败可停用 GCP 节点与 MCP，电脑本地库保持可用；不得删除本地原库或密码笔记。

## 9. 测试标准（验收以本节为准）

### 9.1 测试环境与通用约定

- 先用测试库验收，禁止直接拿正式库试错。
- 测试变量：`HUB_TS_IP=<安装时探测的本机 Tailscale 地址>`、`PUBLIC_IP=<中枢公网 IP>`、`MCP_URL=http://obsidian-hub:27125/mcp`、`TOKEN=<测试令牌>`。验收标准为「绑定探测到的本机 Tailscale 地址」，不绑定任何写死 IP。
- 证据存放：测试日志与截图存仓库外验收目录或链接，报告脱敏，令牌不得进入报告。
- 每条测试记录：执行人、时间、命令、输入、实际输出、通过/失败、证据文件或截图。
- 涉及删除、冲突、离线、重启的测试只在测试库执行。
- “通过”必须有实测证据；命令退出码为 0 不等于业务通过，必须核对文件内容与哈希。

### 9.2 部署与网络测试

| ID | 需求 | 可执行测试 | 期望输出 / 通过判定 |
|---|---|---|---|
| NET-01 | 只绑内网 | 中枢执行 `ss -lntup \| grep -E '22000\|8384\|27125'` 并核对 Syncthing 配置项 | 22000 与 27125 只监听 `$HUB_TS_IP`（TCP+UDP）；8384 只监听 `127.0.0.1`；无 `0.0.0.0`/公网/公网 IPv6 监听；global/local announce、relays、nat 均关闭 |
| NET-02 | 公网与非授权节点不可达 | 外网执行 `curl -m 5 http://$PUBLIC_IP:27125/healthz`、`nc -vz -w 5 $PUBLIC_IP 22000`；非授权 tailnet 节点同样测 22000/27125 | 均超时或拒绝；不得返回 MCP/Syncthing 响应 |
| NET-03 | 不改现有服务 | 部署前后各执行一次现有网关、看板、sing-box、网站健康检查并保存结果 | 四项状态与部署前一致；无端口冲突 |
| NET-04 | 开机自启 | GCP 重启后执行 `systemctl is-enabled syncthing@obsidian obsidian-mcp` 与 `systemctl is-active ...` | 均为 `enabled` 与 `active`；5 分钟内恢复同步 |
| NET-05 | 进程权限 | `ps -o user,cmd -C syncthing,obsidian-mcp` | 两进程用户均为 `obsidian`，无 root 进程 |
| NET-06 | 秘密文件权限 | `stat -c '%a %U:%G %n' /etc/obsidian-hub/secrets.env` | 权限 `640`，属主为 `root:obsidian` 或等价最小权限 |
| NET-07 | Tailscale 异常不改绑 | 停 tailscaled 或制造 IP 不一致后重启服务 | 启动失败且绝不绑定 `0.0.0.0`/公网；告警触发；恢复后自启 |

### 9.3 同步功能测试

| ID | 场景 | 步骤 | 期望输出 / 通过判定 |
|---|---|---|---|
| SYN-01 | 电脑→GCP→手机 | 电脑新建 `测试/同步一.md`，内容含随机串；等待 60 秒 | GCP 与手机文件存在，`sha256sum` 三方一致 |
| SYN-02 | 手机→GCP→电脑 | 手机修改同一文件追加一行；等待 60 秒 | 三方内容与哈希一致，无冲突副本 |
| SYN-03 | 重命名 | 电脑把文件改名为 `测试/同步二.md` | 其他设备旧名消失、新名出现，内容不变 |
| SYN-04 | 删除传播与恢复 | 手机删除测试文件；确认传播后从中枢 `vault/.stversions` 恢复 | 删除先传播到三方；恢复后文件内容等于删除前版本 |
| SYN-05 | 离线补齐 | 手机断网编辑，电脑同时不改；手机恢复联网 | 60 秒内三方一致，无冲突副本 |
| SYN-06 | 双端冲突 | 电脑与手机同时离线修改同一文件不同内容，再先后上线 | 保留正式文件与 `*.sync-conflict-*` 副本，两份内容均可找回；MCP 状态报告冲突数 ≥1 |
| SYN-07 | 密码排除 | 在 `密钥` 目录、大小写变体 `*Password*`/`*PASSWORD*` 测试文件写入随机串，等待两轮同步 | 中枢与手机均不存在该目录/文件；电脑本地仍存在 |
| SYN-12 | 大小写边界 | 大小写变体密码文件、仅大小写重命名、大小写冲突文件名 | 密码文件按大小写不敏感规则排除；三端不出现双文件或同步循环 |
| SYN-13 | .stignore 干跑 | 每台设备用真实文件名样本干跑 | 全部命中预期、合法笔记不误伤、各设备规则等价，留存干跑报告 |
| SYN-14 | MCP 写入同步 | 经 MCP 写入后等待同步到 Windows/Android | 60 秒内到达且哈希一致；MCP 能报告最后可见版本与同步未完成状态 |
| SYN-15 | 插件同步范围 | 新插件/模板/Bases 与插件更新场景 | 同步范围符合 §3.2；手机启用并渲染；插件更新覆盖汉化时有明确恢复流程 |
| SYN-08 | 状态文件排除 | 在电脑打开/关闭 Obsidian 造成 `workspace.json` 变化 | GCP 与手机不产生 workspace 冲突副本 |
| SYN-09 | 中文与空格路径 | 新建 `测试/中文 名称（终稿）.md` 并同步、搜索、读取 | 三方路径与内容一致，MCP 可读 |
| SYN-10 | 大附件边界 | 放入 101MB 测试附件（或约定上限 +1MB） | 按规则排除或明确报错；不得拖垮同步与现有服务 |
| SYN-11 | 断电/杀进程 | 同步大文件时重启 GCP Syncthing 服务 | 恢复后自动续传或重传，最终哈希一致，无半截文件冒充完成 |

### 9.4 MCP 协议与工具测试

通用调用示例（令牌只放环境变量，不写进测试报告）：

```bash
curl -sS "$MCP_URL" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}'
```

| ID | 场景 | 输入 | 期望输出 / 通过判定 |
|---|---|---|---|
| MCP-01 | 初始化与工具列表 | `initialize` 后 `tools/list` | 返回协议版本与第 4.3 节全部工具，工具名与参数模式完整 |
| MCP-02 | 无令牌 | 不带 Authorization 调用 `tools/list` | HTTP 401，不返回工具与路径信息 |
| MCP-03 | 错令牌 | 使用随机错令牌 | HTTP 401；审计日志记录失败但不记录令牌 |
| MCP-04 | 读取与哈希 | `obsidian_read_note` 读取已知笔记 | 正文正确，返回 SHA-256 与 GCP `sha256sum` 一致 |
| MCP-05 | 全文搜索 | 搜索随机串、中文词、标签、Frontmatter 字段 | 均命中正确笔记；分页无重复无漏项 |
| MCP-06 | 新建与幂等 | 同一 `idempotency_key` 连续调用 `obsidian_create_note` 两次 | 只生成一个文件、内容只写一次；两次返回同一路径与哈希 |
| MCP-07 | 幂等冲突 | 同一键改内容再调用 | 返回 `IDEMPOTENCY_CONFLICT`，原文件不变 |
| MCP-08 | 追加与哈希校验 | 用正确哈希追加；再用旧哈希追加 | 第一次成功并返回新哈希；第二次返回 `CONFLICT` 且文件不变 |
| MCP-09 | 标题补丁 | 对指定二级标题追加/替换 | 只改目标章节，其他章节逐字不变 |
| MCP-10 | Frontmatter/标签 | 修改一个字段与一个标签 | YAML 仍可解析，正文不变，搜索能命中新值 |
| MCP-11 | 移动与链接更新 | 移动被双链与 Markdown 链接引用的笔记 | 文件移动成功，引用链接更新为新路径，更新数正确 |
| MCP-12 | 反向链接 | 查询被引用笔记 | 返回全部引用路径，抽查上下文正确 |
| MCP-13 | 删除保护 | 无 `confirm`、错哈希、只读令牌分别尝试删除 | 三次均拒绝且文件存在；具备权限且参数正确时才删除并可从版本保留恢复 |
| MCP-14 | 路径穿越 | 读取 `../secrets.env`、`/etc/passwd`、绝对路径 | 全部拒绝，不泄露文件是否存在 |
| MCP-15 | 符号链接逃逸 | 在库内建指向 `/etc` 的符号链接后读取 | 拒绝访问，审计日志记录 |
| MCP-16 | 秘密路径拒绝 | 读取 `.obsidian/plugins/x/data.json` 与密码目录 | 全部拒绝；即使文件被误同步到 GCP 也不返回 |
| MCP-17 | 并发写 | 两 Agent 用同一旧哈希同时写同一文件 | 只有一个成功；另一个得 `CONFLICT`；最终文件是成功者完整版本，无拼接损坏 |
| MCP-18 | 写入中杀进程 | 大内容写入时杀 MCP 进程并重启 | 文件要么是旧完整版，要么是新完整版；不得半截；服务恢复后可继续调用 |
| MCP-19 | 超限请求 | 发送 >4MB 请求体、读取 >8MB 笔记 | 明确返回超限错误，服务不崩溃，内存不异常增长 |
| MCP-20 | 状态真实性 | 人为制造离线设备与冲突文件后调用 `obsidian_status` | 离线、待同步、冲突数与 Syncthing 界面一致，不得报假“已同步” |
| MCP-21 | 跨端离线并发 | 电脑离线改 A，MCP 用中枢当前哈希写 A，电脑上线 | 生成冲突副本、两份内容均可找回，status 冲突数 ≥1 |
| MCP-22 | 幂等崩溃窗口 | 写前、rename 后记录前、记录后 kill -9 并重试同一幂等键 | 符合 WAL 一致性契约；无重复追加、无返回成功但文件为空；审计一致 |
| MCP-23 | 令牌 scope | 只读/已吊销/过期/旧令牌、跨 scope 写删、令牌轮换 | 全部按授权拒绝；审计只含 agent_id/前缀；日志无完整令牌 |
| MCP-24 | 索引新鲜度 | 外部改文件后 15 秒内搜索；索引损坏重建；分页翻页 | 不返回过期结果；自动重建；分页无重漏，游标失效有明确错误 |
| MCP-25 | 协议负例 | 超 4MB 请求、超 8MB 读取、畸形 JSON、错误 Accept/Protocol-Version、无 session 后续请求、GET/DELETE | 返回规范错误，进程不崩溃、内存不异常增长，无敏感信息泄露 |
| MCP-26 | 路径负例 | URL 编码 `..`、反斜杠、NUL、目录层符号链接、硬链接、尾随点 | 全部拒绝；错误不泄露目标是否存在；写入不跟随链接逃逸 |

### 9.5 快照、恢复与迁移测试

| ID | 场景 | 步骤 | 期望输出 / 通过判定 |
|---|---|---|---|
| BAK-01 | 定时快照 | 修改测试笔记，手动触发快照 timer | 产生新提交，提交内容与当时同步库一致 |
| BAK-02 | 无变化不提交 | 连续触发两次快照且中间不改文件 | 第二次无新提交 |
| BAK-03 | 秘密扫描拦截 | 在测试库放疑似私钥文件后触发快照 | 快照中止并报警；报告只有文件名，无秘密正文 |
| BAK-04 | 快照恢复 | 删除测试笔记并传播，再按恢复流程从快照恢复 | 笔记恢复且同步回电脑与手机，哈希与快照一致 |
| BAK-05 | 磁盘阈值 | 用临时文件把测试分区/目录推过告警阈值（或调低阈值模拟） | 产生告警；超过暂停阈值时快照暂停且同步不被删文件 |
| BAK-06 | 迁移演练 | 把配置与数据复制到临时目录/测试机，按说明启动 | 新节点能接管同步与 MCP；旧节点停用后无双写 |
| BAK-07 | 在线恢复不回写 | 客户端在线时按 §5 恢复流程从旧快照恢复 | 暂停写入与 Syncthing 流程被遵守；恢复后不被旧端回写，三端哈希一致 |
| BAK-08 | 扫描时序与异地备份 | 快照前放入私钥/token 文本检查 Git 对象库；从异地加密备份恢复 | 扫描在 git add 前阻断；对象库无秘密明文；异地备份可在新机恢复；报告不泄密 |

### 9.6 仓库与迁移测试

| ID | 场景 | 步骤 | 期望输出 / 通过判定 |
|---|---|---|---|
| MIG-01 | 仓库无秘密无数据 | 对代码仓库执行秘密扫描与 `git ls-files` 检查 | 无令牌、密钥、笔记文件；`config/hub.env` 与备份包不在仓库内 |
| MIG-02 | 新机一键安装 | 干净 Debian/Ubuntu + Tailscale 新机 clone 仓库后执行 `install.sh` | 服务启用、健康检查全绿、无公网监听；全程不改防火墙 |
| MIG-03 | 地址自动探测 | 新机配置 `HUB_TS_IP` 留空安装 | 自动探测到本机 100.x 地址并正确渲染单元；探测失败时拒绝安装 |
| MIG-04 | 整机迁移 | 测试库从旧机执行 `migrate.sh` 到新机 | 笔记、快照、Syncthing 身份完整到达；电脑/手机只改设备地址即恢复同步 |
| MIG-05 | Agent 无感 | 迁移后 Agent 用原 `obsidian-hub` 地址调用 MCP | 调用成功，令牌与配置未改 |
| MIG-06 | 迁移回滚 | 新机验证失败后按手册切回旧机 | 旧机服务与同步恢复，数据以旧机为准，无丢失 |

### 9.7 性能与稳定性测试

| ID | 场景 | 方法 | 通过判定 |
|---|---|---|---|
| PERF-01 | 资源占用 | 服务运行 30 分钟后看 `systemctl status` 与 `ps` RSS | Syncthing ≤180MB、MCP ≤120MB、合计 ≤300MB |
| PERF-02 | 搜索性能 | 生成 5000 篇测试笔记，连续搜索 20 次取 P95 | P95 ≤2 秒，结果正确 |
| PERF-03 | 读取性能 | 连续读取 100 篇普通笔记取 P95 | P95 ≤300ms（内网） |
| PERF-04 | 同步延迟 | 电脑连续改 20 次小笔记，记录手机/GCP 到达时间 | P95 ≤60 秒，无冲突副本 |
| PERF-05 | 现有服务影响 | 压测期间检查网关、看板、sing-box、网站 | 无中断、无明显延迟劣化；整机无 OOM |
| PERF-06 | 72 小时稳定性 | 正式接入前测试库连续运行 72 小时 | 无崩溃、无假同步、无未解释冲突；日志无令牌/正文泄露 |
| PERF-07 | 边界与阈值 | 100MB 边界附件、同步中途进程重启、出口流量/磁盘阈值 | 超限文件被拒绝或排除；无半截文件；阈值告警且不自动删除笔记 |

### 9.8 富文档与 AI 记忆测试

| ID | 场景 | 通过判定 |
|---|---|---|
| DOC-01 | 经 MCP 创建含中文/表格/脚注/callout/公式/任务列表的 Markdown | 三端 60 秒内一致；Windows 与 Android 阅读视图渲染截图通过；哈希一致 |
| DOC-02 | 生成 Mermaid flowchart/sequence/pie | 三端渲染成功；中文、括号、引号节点不破坏；不支持图种明确禁止 |
| DOC-03 | 生成 Tasks 待办（截止/计划/开始/优先级/重复/完成） | Tasks 插件识别；手机勾选同步回桌面；完成日期与状态无损坏 |
| DOC-04 | 北京时间 00:05 生成「今天/明天」待办 | 日期为 Asia/Shanghai 当天，非 UTC 前一天 |
| DOC-05 | 对含重名二级标题、围栏内 `#`、YAML 注释的笔记 patch | 围栏内不修改；重名标题拒绝；其余章节逐字不变；YAML 可解析 |
| DOC-06 | Canvas 写入尝试 | 默认拒绝且不产生损坏文件（除非提供 JSON schema 专用工具并三端可打开） |
| DOC-07 | `.excalidraw.md` 通用写入尝试 | 拒绝并保持原文件哈希不变 |
| DOC-08 | 移动被 heading/block 链接、alias、嵌入、Markdown 链接引用的笔记 | 链接更新计数准确；歧义链接不改写并报告；代码块内伪链接不变；失败可回滚 |
| DOC-09 | 文件名边界：大小写冲突、Windows 保留名、Unicode 等价、中文空格 emoji | 非法/冲突路径拒绝；合法路径三端可读；无同步循环或双文件 |
| DOC-10 | 插件在 Android 按同步配置启用 | 图表、任务查询、Dataview 等按约定渲染；失败有记录 |
| MEM-01 | 按约定写入共享与私有记忆 | 目录结构与 frontmatter 正确；可搜索/读取；60 秒内桌面/手机可见 |
| MEM-02 | 两 Agent 并发追加同一记忆文件 | 一个成功、另一个 CONFLICT 后可重试；无静默覆盖/拼接 |
| MEM-03 | 记忆含疑似 token/私钥 | 阻断/告警；不进快照对象库与日志；报告只含文件名 |
| MEM-04 | 记忆令牌越权写用户笔记、只读令牌写删 | 全部拒绝并审计；不泄露路径是否存在 |

### 9.9 上线门槛

以下任一不满足，不得接入正式库：

1. NET-01、NET-02、SYN-07、MCP-02、MCP-14、MCP-15、MCP-16 任一失败。
2. 历史密码/API 密钥类笔记去向未确认，或密码散落在普通笔记中未清理；`.stignore` 未逐台干跑留证（SYN-13）。
3. 本地完整备份未完成或恢复未验证。
4. 删除恢复（SYN-04）或快照恢复（BAK-04）未通过。
5. 现有网关、看板、sing-box、网站任一因部署受影响且未恢复。

## 10. 已确认与待确认信息

已确认（DSH 评审核对，2026-12-31）：

1. Windows 库路径 `H:\Obsidian`；小库，以 Markdown、模板、示例、插件为主；具体体积部署前重新盘点。
2. 密码目录名为 `密钥`，当前为空；历史最近文件曾出现密码/API 密钥类笔记路径，去向待确认（上线门槛）。
3. 已装第三方插件：Dataview、Excalidraw、Tasks、Templater、Charts、QuickAdd、Omnisearch。
4. AI 记忆与富文档纳入一期（维护者 2026-12-31 15:14）。
5. MCP 删除权限默认关闭；快照每小时一次。

待确认：

1. 历史密码/API 密钥类笔记现在在哪里，是否已移出同步库。
2. 手机是否愿意安装 Syncthing-Fork 并关闭其电池优化。
3. `.obsidian` 配置同步范围默认方案是否接受。
