# Obsidian Hub 方案评审报告（对应 SPEC v1.1）

- 评审日期：2026-12-31
- 评审对象：`README.md`、`SPEC.md`（v1.1）、`docs/MIGRATION.md`、`src/README.md`，以及 `config/`、`deploy/`、`scripts/` 的现有骨架
- 评审基线：`26ba2f6`（`Obsidian Hub: portable Syncthing+MCP spec, deploy and migration scaffolding`）
- 评审范围：仅 Obsidian 同步、备份、MCP 规格与知识库内容方案
- 不在范围：服务器实际部署、代码实现验收、任何 Agent 调度/编排系统
- 评审方式：文档审查 + 本机只读核对；未登录服务器、未改动生产配置

## 1. 结论摘要

**方向正确，v1.1 可以继续迭代，但修订前不建议把正式库接入 GCP，也不建议宣称 MCP 已可交付。**

v1.1 相对 v1.0 明显补强了可迁移性：代码与数据分离、稳定的 Tailscale MagicDNS 名称、`HUB_TS_IP` 自动探测、Syncthing 身份随迁移包走、版本目录与回滚、MIG-01..06 验收。不过仍存在：

- **10 项 P0 问题**：路径矛盾、地址硬编码、`.stversions` 未定、`.stignore` 占位符与漏排风险、富文档与 AI 记忆未入规格、跨端冲突语义、幂等崩溃一致性、恢复流程、快照异地备份、README 状态与测试数不准确。
- **P1 问题**：健康检查鉴权、Tailscale ACL、100MB 限制、`data.json` 同步后果、MCP 协议细节、Markdown/文件名规则、中文搜索语义、磁盘与出口流量、§10 待确认项过时。
- 对当前目标（AI 生成 Mermaid、Charts、Tasks、待办、Markdown 与 AI 记忆），v1.1 仍然只描述了“文件 CRUD”，未把这些内容格式和记忆模型写成可验收的条款。

### 建议处置

1. 先完成本报告的 P0 修订，更新 `README.md`、`SPEC.md`、`docs/MIGRATION.md` 与脚本骨架中的一致性问题。
2. 按“测试库验收 → 正式库接入”的既有顺序推进；正式库接入前完成 `.stignore` 干跑、密码历史审计和本地完整备份。
3. 将本报告建议的新增测试纳入验收；未通过前不得把 MCP 写入权限开放给生产库。

> 本报告是文档评审，不替代 `SPEC.md` 第 9 节要求的实测验收；其中所有“通过”判定仍需执行记录、日志与截图证据。

## 2. P0 问题（实现/部署前必须解决）

### REV-01 秘密文件与配置路径存在两套写法

- **证据**：`SPEC.md` §2.2 写 `/etc/obsidian-mcp/config.yaml` 与 `/etc/obsidian-mcp/secrets.env`；`README.md` 与 `docs/MIGRATION.md` 写 `/etc/obsidian-hub/secrets.env`，`README.md` 安全红线也使用 `obsidian-hub` 路径。
- **风险**：安装脚本、systemd `EnvironmentFile=`、健康检查、令牌轮换、迁移手册可能各读一个位置，造成“令牌明明放了却 401”或秘密权限未被检查。
- **必须修改**：统一采用 `/etc/obsidian-hub/config.yaml` 与 `/etc/obsidian-hub/secrets.env`（与 v1.1 的 `obsidian-hub` 命名一致），并同步更新 SPEC §2.2、systemd 说明、README、MIGRATION 与所有脚本路径；提交前用仓库级搜索确认不存在 `obsidian-mcp/` 目录残留。

### REV-02 文档同时要求“动态 MagicDNS 地址”和“写死 GCP 地址”

- **证据**：v1.1 的目标与 2.4 写 Agent 使用 `obsidian-hub` MagicDNS 名称、`HUB_TS_IP` 自动探测、代码与配置不写死 GCP 地址；但：
  - `SPEC.md` §4.1 端点仍是 `http://100.64.0.1:27125/mcp`；
  - `SPEC.md` §9.1 仍写 `GCP_TS=100.64.0.1`；
  - `NET-01` 期望 `22000`/`27125` 只监听 `100.64.0.1`；
  - `NET-02` 写死公网 IP `203.0.113.1`。
- **风险**：迁移到新机或 Tailscale IP 改变后，验收测试与实现配置会指向旧地址；与“可迁移”目标冲突。
- **必须修改**：MCP 端点规范化为 `http://obsidian-hub:27125/mcp`；测试环境变量改为 `HUB_TS_IP`（当前实际探测值）与 `PUBLIC_IP`，验收标准改为“绑定探测到的本机 Tailscale 地址”，不再绑定 `100.64.0.1`；NET-02 用变量执行。

### REV-03 `.stversions` 的位置未定

- **证据**：`SPEC.md` §2.2 目录树写 `/srv/obsidian/.stversions`；§3.1/§3.2 又提到 `vault/.stversions`，并要求“二选一并固定”；SYN-04 只写“从 GCP `.stversions` 恢复”。
- **风险**：版本目录定位、权限、Syncthing 自动忽略规则、MCP 拒绝列表、快照排除、恢复测试脚本都会依赖这个选择。
- **建议**：统一为 Syncthing 默认的 `/srv/obsidian/vault/.stversions`；MCP 明确拒绝 `.stversions/**`；Git 快照排除；若坚持放外面，必须写明 folder `versionsPath` 配置与对应权限。
- **验收**：目录树、§3.1、§3.2、§5、SYN-04、BAK-04 的路径全部一致。

### REV-04 `.stignore` 仍含占位符，且对大小写/历史密码覆盖不足

- **证据**：`SPEC.md` §3.2 仍写 `<PASSWORD_DIR>`；规则包含 `**/*password*` 等区分大小写的模式（Linux 上默认大小写敏感）；没有 `.git/**`、`id_rsa*`、`*credential*` 等常见秘密模式；SYN-07 只测试 `*password*` 与“密码目录”。
- **已核对**：Windows 库 `H:\Obsidian` 存在 `密钥` 目录，目前为空；但 Obsidian 的最近文件历史曾出现账号密码类、API 密钥类笔记路径。**目录为空不能作为安全结论**。
- **必须修改**：
  1. 把 `<PASSWORD_DIR>` 落实为实际目录名（当前为 `密钥`），并确认是否需要同时排除其所有子路径；
  2. 对 `password/passwd/secret/token/口令/密码` 等等价规则做大小写不敏感处理（按部署的 Syncthing 版本所支持的忽略修饰符实测）；
  3. 补 `.git/**`、`id_rsa*`、`*credential*`、`*.ovpn`、`*.age`、`*.gpg` 等常见秘密文件名/扩展名；
  4. 上线前在每台设备逐台干跑真实文件名清单，输出“命中排除/未命中”记录；不得只看规则文本；
  5. 先确认历史上密码/API 密钥类笔记现在在哪里。若密码散落在普通笔记中，按 §3.2 红线停止上线，先迁往密码管理器或移出同步库。

### REV-05 未覆盖用户的核心目标：AI 生成的富文档与记忆

- **证据**：`SPEC.md` §4.3 工具集只覆盖 `.md/.txt/.canvas` 的基础读写、移动、删除；没有定义 Mermaid、Charts、Tasks、Dataview、Bases 等生成物的格式与验收；没有 AI 记忆目录、frontmatter 约定、并发写入规则；也没有结构校验工具。
- **建议**：新增“内容能力”章节（可独立成 `docs/KB-DESIGN.md`，不一定要塞进部署 SPEC），至少明确：
  - **第一期可写**：`.md`（UTF-8、基础 Markdown、Obsidian 扩展语法、Mermaid 围栏、Tasks 任务行、Charts `chart` 块、Dataview 查询块）；`.txt`；其他扩展名默认拒绝或只读。
  - **默认不可写**：`.canvas`（除非提供 JSON schema 校验的专用工具）、`.excalidraw.md`（避免通用 patch 破坏 Excalidraw 结构）、`.obsidian/**`、二进制附件。
  - **附件**：当前 MCP 不能写入图片/PDF；若需要 AI 生成图片，需另设流式上传接口，不能沿用 4MB 请求限制。
  - **校验工具**：新增只读 `obsidian_validate_note`，检查 YAML frontmatter 可解析、代码围栏闭合、Mermaid 围栏、Tasks 日期格式、未解析链接、文件大小等；写入流程为“校验 → 写入 → 返回 SHA-256”。
  - **待办与时间**：固定 Tasks 语法样例；GCP 为 UTC 时，AI 生成“今天/明天”必须使用 `Asia/Shanghai`；`obsidian_status` 增加服务器时间/时区，或新增 `obsidian_now`；明确 MCP 写 `- [x]` 是否自动补 `✅` 完成日期（建议由客户端 Tasks 勾选处理，或规范 AI 显式写出）。
  - **移动端渲染验收**：不能只验文本哈希，需在 Android Obsidian 阅读视图确认 Mermaid、Charts、Tasks、Dataview、Bases 真实渲染；插件需安装并启用且满足最低 Obsidian 版本。

### REV-06 `expected_sha256` 对跨端并发保护被写成了绝对保证

- **证据**：§3.3/§4.2 写“MCP 必须用哈希校验阻止覆盖已变化文件”；实际 MCP 只能看到 GCP 当前视图。
- **反例**：电脑离线改 `A.md` 尚未同步 → Agent 在 GCP 以最新哈希写 `A.md` 成功 → 电脑上线 → Syncthing 两侧都改，产生 `*.sync-conflict-*`。
- **必须修改**：措辞改为“哈希校验防止覆盖 MCP 当前可见的已变化文件；跨端并发以 Syncthing 冲突副本兜底，必须通过 `obsidian_status`/`obsidian_list_conflicts` 报告，不得宣称无冲突”。新增测试 `MCP-21`：模拟上述时序并核对冲突副本双方内容都在。

### REV-07 幂等键与文件写入不是同一事务，崩溃语义不成立

- **证据**：§4.2 要求同一幂等键“只生效一次”，§4.4 只规定文件同目录临时文件 + `fsync` + 原子重命名；没有规定幂等记录与文件写入之间的崩溃恢复。
- **反例**：追加内容已 rename 成功、幂等记录尚未写盘时进程被杀；重试会再追加一次。反过来幂等记录已写、文件未写则返回成功但内容缺失。
- **必须修改**：二选一并写入 SPEC：
  - 方案 A：持久化意图/WAL（记录 file、request_hash、old_sha、new_sha、idempotency_key），启动时按 `new_sha` 对账并确定性完成/回滚；
  - 方案 B：明确降低为“至少一次 + 冲突检测”，取消严格恰好一次承诺。
- **测试**：`MCP-22` 覆盖写入前、rename 后记录前、记录后三个 kill 点，并验证重试结果、审计记录与文件内容一致。

### REV-08 恢复流程只停 MCP 不足以阻止旧端回写

- **证据**：§5.5 只要求“先停 MCP 写入”，然后覆盖同步库并等待 Syncthing 传播。
- **风险**：GCP Syncthing 仍在运行会把恢复内容传出；Windows/Android 若仍在线或保留旧版本，会重新上传旧内容，导致恢复结果被覆盖或产生冲突。
- **必须修改**：恢复流程至少包含：停 MCP → 暂停/停止 GCP Syncthing 文件夹 → 通知各客户端暂停同步或退出 Obsidian → 临时目录检出核对哈希 → 替换 vault 并保留现场副本 → 重启 GCP Syncthing 与 MCP → 客户端上线核对。若只恢复单文件，也要明确客户端不得同时写入。
- **测试**：`BAK-07` 恢复旧快照时三端客户端都在线，验证不会发生旧内容重新传播或第二份冲突副本；恢复后三端哈希一致。

### REV-09 快照只有 GCP 本地一份，且秘密扫描时序未规定

- **证据**：§5.4 明确“只存 GCP 本地”；§5.3 只说提交前秘密扫描，没有要求 `git add` 之前扫描；磁盘故障会同时丢失 vault、`.stversions` 和 `snapshots`。
- **必须修改**：
  - 增加**异地加密备份**：定期（建议每日）把快照以加密方式（如 `age`/GPG 或 `git bundle` + 加密）复制到 Windows 或其他存储；验证可恢复；备份包不含秘密文件。
  - 秘密扫描必须在 `git add` 之前扫描工作树；命中时不能有任何秘密 blob 进入 `.git/objects`，测试 BAK-03 需检查对象库与日志。
  - 快照排除列表与 `.stignore` 对齐：至少排除 `.git`、`.stversions`、`.trash`、`.obsidian/plugins/*/data.json`、`.obsidian/workspace*.json`、`.obsidian/cache`、临时文件以及秘密命中文件。
  - 规定快照保留/GC 策略与定时器防重入（flock/锁文件），记录最近成功/失败时间供健康检查读取。
  - 磁盘超过 80% 告警、90% 暂停快照的阈值在 §5.6/§7 已有，但需明确“暂停快照不影响同步，不删除数据”。

### REV-10 README 统计与实现状态不准确

- **证据**：`README.md` 第 59 行写“规格与 49 条验收测试见 SPEC.md”；实际统计为 **55** 个 ID：NET 6 + SYN 11 + MCP 20 + BAK 6 + MIG 6 + PERF 6。`src/README.md` 表明 MCP 源码尚未实现，`scripts/`、`deploy/` 目前是骨架，但 README 的“快速开始/一键迁移”没有显式标注“实现阶段/未演练”。
- **必须修改**：更新为 55 条；在 README 顶部或“快速开始”前增加实现状态说明（例如“设计完成，脚本与 MCP 待实现/待测试”）；避免读者把脚手架当成已验收的安装介质。

## 3. P1 问题（建议同批修订或近期补齐）

### REV-11 `/healthz` 鉴权二义性，状态模型未定义

- §2.3 写“无正文数据；仍建议带令牌”，应改为硬性要求：`/healthz` 同样要求 Bearer token（或独立监听且无敏感数据的明确方案）；建议定义 `200 ok` / `503 degraded` JSON 字段：`syncthing`、`mcp`、`bound_addr`、`tailscale_ip_ok`、`last_sync_at`、`pending_items`、`conflicts`、`disk_pct`。字段来源与“未知”表达要可验证。
- 告警 5 分钟周期需带去重/冷静期，避免邮件风暴。

### REV-12 网络硬性要求缺少可执行验收

- 增加：
  - `ss -lntup` 检查 TCP **和 UDP**（Quad/QUIC）无 `0.0.0.0`/公网/公网 IPv6 监听；`22000`、`27125` 只绑定 Tailscale 地址；`8384` 只绑定 `127.0.0.1`。
  - Syncthing 配置项核验：`globalAnnounceEnabled=false`、`localAnnounceEnabled=false`、`relaysEnabled=false`、`natEnabled=false`、`listenAddresses` 仅 `tcp://<tailscale-ip>:22000`（如禁用 QUIC 要写明）；各设备地址写 `tcp://<tailscale-ip>:22000`。
  - Tailscale ACL：仅批准的设备可访问 22000/27125；NET-02 从公网和非授权节点各测一次。
  - Tailscale IP 变化/不可用：`ExecStartPre` 检查失败，服务不得改绑公网或 0.0.0.0，告警触发（新增 NET-07）。
  - systemd `After=tailscaled.service`，重启策略与启动失败告警。

### REV-13 100MB 单文件限制没有执行机制

- §3.2 写“建议 100MB”，SYN-10 要求 101MB 附件被排除或明确报错；但没有说明哪一层执行：Syncthing 版本是否支持文件夹大小上限、Windows/Android 客户端是否使用忽略规则、MCP 写入是否限制单文件大小。
- 需要确定执行层并把配置写进 `config/hub.env.example`/文档；无法底层执行时，至少 MCP 写入端拒绝并明确记录人工控制项。检查 Mermaid/Charts/示例图均远低于该值，不影响当前内容。

### REV-14 `.obsidian/plugins/*/data.json` 全排除的后果要写清

- 全排除会带来：Tasks 自定义状态、Dataview/Templater 设置、Charts 设置、QuickAdd 捕获配置、Excalidraw 的 AI Provider 配置在 Windows/Linux/手机间不一致；手机/新设备看不到 Windows 上设置的模板目录（`templates_folder`）等。当前 `.obsidian/plugins/obsidian-excalidraw-plugin/data.json` 含 AI Provider 配置，继续排除合理。
- 建议：在 SPEC 写明“各端插件需重新配置，默认语法不受影响”，或改为**白名单**仅同步非秘密配置（Tasks/Dataview/Templater/Charts）；QuickAdd、Excalidraw 的 data.json 继续排除。无论哪种，都要有专门验收（插件设置是否跨端一致/是否会产生密钥外泄）。
- `.obsidian/plugins` 会同步插件本体（含已汉化的 Dataview/Templater 等），但插件更新会覆盖汉化；这是内容维护约定，应写入知识库文档并做端到端验证（更新后选择插件设置同步或重新应用）。

### REV-15 MCP 协议与令牌细节不足

- 需要明确：MCP 协议版本（如 `2025-06-18` 或所用 SDK 版本）、`Mcp-Session-Id` 与 `MCP-Protocol-Version`、`notifications/initialized` 返回 202、是否支持 GET SSE/DELETE（不支持时返回 405）、`Accept` 处理、Origin 校验、错误 JSON-RPC 响应格式。
- 令牌：每 Agent 独立 agent_id/scope（read/write/delete 可选路径白名单）、过期/吊销/轮换、常量时间比较、401 带 `WWW-Authenticate`、日志只记 agent_id/前缀不记完整令牌；限流与并发（建议每 Agent 并发上限、按文件锁、请求超时覆盖搜索）。增加错误码表：`NOT_FOUND`、`CONFLICT`、`INVALID_PATH`、`FORBIDDEN`、`PAYLOAD_TOO_LARGE`、`AMBIGUOUS_TARGET`、`IDEMPOTENCY_CONFLICT`、`UNSUPPORTED_FILE_TYPE` 等，并给出每个工具的正式 JSON Schema。

### REV-16 Markdown、文件名与补丁语义未规定

- 编码 UTF-8（无 BOM）、换行 LF；非法 UTF-8 拒绝；路径长度限制；Unicode NFC；Windows 保留名 `CON/PRN/AUX/NUL/COM1..9/LPT1..9`；禁止仅大小写不同的文件名（`Note.md` 与 `note.md` 在 Windows/Android 冲突）；拒绝结尾点和空格。
- `patch_note`：代码围栏/行内代码中的 `#` 不是标题；重复标题默认拒绝并报 `AMBIGUOUS_TARGET`；Frontmatter YAML 保留顺序/注释（或明确规范化）；标题补丁不得改动其他章节。
- `move_note`：`[[note#heading]]`、`[[note#^block]]`、`[[note|alias]]`、嵌入、Markdown 链接的更新规则；模糊链接不改写并报告；代码块内伪链接不改写；失败回滚。
- 所有这些要有 `DOC-05`/`DOC-08`/`DOC-09` 验证；新增 `obsidian_validate_note` 的契约见 REV-05。

### REV-17 中文搜索、索引与性能约束需具体化

- 明确中文按子串/ngram 命中而非英文分词；大小写/全半角/简繁归一策略；只索引白名单文本扩展名，跳过 `.obsidian`、`.stversions`、排除路径与二进制；搜索片段不得来自秘密命中文件。
- “文件变化后 10 秒内结果反映新内容”的计时起点要定义（建议从文件写入 GCP vault 完成起算，留 10–15 秒余量；MCP 自身写入即时失效索引）；Syncthing watcher 延迟 10 秒本身可能吃满该预算，建议 MCP 独立监听 vault 文件变化或调整 SLA。
- 索引存储位置 `/srv/obsidian/state/`，不进同步与快照；索引损坏自动重建、重建期间状态 `indexing`；分页稳定（游标绑定索引版本，版本失效返回明确错误）。
- 在 e2-micro 1GB 内存约束下，5000 篇 120MB 常驻上限要求不能把全量倒排索引放内存；需磁盘索引（如 SQLite trigram）并在 SPEC 中说明选型约束，避免实现阶段返工。

### REV-18 磁盘、快照增长与 GCP 出口流量

- Git 快照没有保留/GC 策略，长期运行可能占满 30GB；建议规定保留窗口与清理流程。
- 大附件/同步流量经 GCP 会消耗出口流量；虽然当前库很小（以文本与少量图数为主），仍建议把“出口流量/磁盘使用”纳入监控阈值，超限只告警不自动删除笔记。
- 迁移前 `DATA_ROOT` 占用、快照、版本目录合计需在迁移检查中列出；MIGRATION 已写 1.5 倍空间，建议补上旧机保留一周的磁盘预算。

### REV-19 第 10 节“待确认信息”已部分过时

当前可确认或应更新的事实：

1. 正式库路径为 `H:\Obsidian`（Windows）；仓库正文较小、以 Markdown 与图标/绘图为主。
2. `密钥` 目录存在且当前为空；历史最近文件曾出现密码/API 密钥类笔记路径，需确认其去向后再判断是否可上线（不得仅凭目录为空放行）。
3. 本机当前已安装 7 个第三方插件（Dataview、Excalidraw、Tasks、Templater、Charts、QuickAdd、Omnisearch）；在 Windows 上还配置了资料库模板与 Bases 视图，这些属于知识库内容，不应写入代码仓库或同步规范中的敏感配置。
4. SPEC §10 第 5 项“手机是否愿意安装 Syncthing-Fork 并关闭电池优化”仍是待确认；按当前 v1.1 架构手机为 Android。
5. MCP 删除权限默认关闭的建议保留；快照频率建议维持每小时（仓库很小、无变化不提交，CPU/磁盘开销低；若改为 6 小时，需同步更新 SPEC 与 MIGRATION）。

### REV-20 文档一致性与证据留档

- README 的“快速开始”在 MCP 未实现前可能被误读为可部署完整体；建议在 `README.md` 顶部加状态徽段：“阶段：设计/脚手架；MCP 源码、脚本实测、验收证据待补”。
- 建议建立验收证据目录或链接方式（测试日志、gh 通过记录），并在 SPEC 第 9 节明确证据格式与保存位置；当前仅写“每条测试记录执行人、时间、命令……证据文件或截图”，未规定存放与脱敏方式（令牌不能进入报告）。
- mentions `src/README.md` 中“MCP-01 ~ MCP-20 为准”，但 v1.1 还有 MIG 等验收门；建议改为“以 SPEC 第 9 节全部条目为准”。

## 4. 建议新增的验收测试（追加到第 9 节）

以下 ID 不改变既有测试，只补齐富文档、记忆、并发与恢复边界。

| 新 ID | 场景 | 通过判定（必须实测） |
|---|---|---|
| DOC-01 | 经 MCP 创建含中文/表格/脚注/callout/公式/任务列表的基础 Markdown | 三端同步 60 秒内一致；Windows 与 Android Obsidian 阅读视图渲染截图通过；哈希一致 |
| DOC-02 | 生成 Mermaid `flowchart TD`、`sequenceDiagram`、`pie`（及实测支持的 `xychart`） | 三端渲染成功；中文、括号、引号、换行节点不破坏；不支持的图种明确禁止 |
| DOC-03 | 生成 Tasks 待办（截止/计划/开始/优先级/重复/完成） | Tasks 插件识别；手机勾选后同步回桌面；完成日期与状态无损坏 |
| DOC-04 | 北京时间 00:05 生成“今天/明天”待办 | 日期为 `Asia/Shanghai` 当天，而非 UTC 前一天 |
| DOC-05 | 对含重名二级标题、代码围栏内 `#`、YAML 注释的笔记 patch | 代码围栏内不修改；重名标题拒绝或按约定消歧；其余章节逐字不变；YAML 可解析 |
| DOC-06 | Canvas 有效/无效 JSON 或写入拒绝 | 有效 JSON 在三端可打开；无效 JSON 被拒绝且不出现损坏文件；否则确认 `.canvas` 移出可写白名单 |
| DOC-07 | `.excalidraw.md` 通用写入尝试（若未提供专用工具应拒绝） | 拒绝并保持原文件哈希不变；或专用工具通过 schema 校验后正常打开 |
| DOC-08 | 移动被 `[[note#heading]]`、`[[note#^block]]`、alias、嵌入、Markdown 链接引用的笔记 | 链接更新计数准确；歧义链接不改写并报告；代码块内伪链接不变；失败可回滚 |
| DOC-09 | 文件名边界：大小写冲突、Windows 保留名、Unicode 规范等价、中文空格 emoji | 非法/冲突路径拒绝；合法路径三端可读；不产生同步循环或双文件 |
| DOC-10 | 当前 7 个插件在 Android 上按同步配置启用 | 图表、任务查询、Dataview、Omnisearch 等各端按约定渲染；插件版本 ≥ minAppVersion；失败有记录 |
| MEM-01 | 按约定写入共享记忆与私有记忆 | `AI/记忆/agents/<agent_id>/` 与 `shared/` 结构、frontmatter 正确；可搜索/读取；60 秒内桌面/手机可见 |
| MEM-02 | 两 Agent 并发追加同一记忆文件 | 一个成功、另一个 `CONFLICT` 后可重试，或分文件无冲突；无静默覆盖/拼接 |
| MEM-03 | 记忆文件包含疑似 token/私钥文本 | 按约定阻断/告警；不进入 Git 快照对象库与日志；报告只含文件名 |
| MEM-04 | 记忆路径型令牌越权写用户笔记、只读令牌尝试写/删 | 全部拒绝并审计；越权请求不泄露路径是否存在 |
| MCP-21 | 电脑离线修改 A 文件，同时 MCP 用 GCP 当前哈希写入，随后电脑上线 | 生成冲突副本、两份内容均可找回，`obsidian_status` 冲突数 ≥1；不能宣称无冲突 |
| MCP-22 | 写前、rename 后记录前、记录后 kill -9 并重试同一幂等键 | 符合明确的一致性契约；无重复追加、无返回成功但文件为空；审计一致 |
| MCP-23 | 只读/已吊销/过期/旧令牌、跨 scope 写/删、令牌轮换 | 全部按授权拒绝；审计只含 agent_id/前缀；日志无完整令牌 |
| MCP-24 | 外部新增/修改文件后 10–15 秒内搜索；索引损坏重建；分页翻页 | 不返回过期结果；自动重建；分页无重漏，游标失效有明确错误 |
| MCP-25 | 超 4MB 请求、超 8MB 读取、畸形 JSON、错误 Accept/Protocol-Version、无 session 后续请求、GET/DELETE | 返回规范错误，进程不崩溃、内存不异常增长，无敏感信息泄露 |
| MCP-26 | URL 编码 `..`、反斜杠、NUL、目录层符号链接、硬链接、ADS/尾随点 | 全部拒绝；错误不泄露目标是否存在；写入不得跟随链接逃逸 |
| SYN-12 | 大小写变体密码文件、仅大小写重命名、大小写冲突文件名 | `.stignore` 按大小写不敏感规则排除密码文件；三端不出现双文件或同步循环 |
| SYN-13 | 每台设备 `.stignore` 干跑清单与真实文件名样本 | 所有样本命中预期；合法笔记不误伤；各设备规则等价；留存干跑报告 |
| SYN-14 | 经 MCP 写入后由 Syncthing 同步到 Windows/Android | 60 秒内到达且哈希一致；MCP 能报告最后可见版本与同步未完成状态 |
| SYN-15 | 新插件/模板/Bases 与插件更新场景 | 同步范围符合 SPEC；手机启用并渲染；插件更新覆盖汉化时有明确恢复流程 |
| BAK-07 | 客户端在线时从旧快照恢复 | 先暂停所有写入与 Syncthing 的流程被遵守；恢复后不被旧端回写，三端哈希一致 |
| BAK-08 | 快照前放入私钥/token 文本，检查 Git 对象库；从异地加密备份恢复 | 扫描在 git add 前阻断；对象库无秘密明文；异地备份可在新机恢复；报告不泄密 |
| NET-07 | Tailscale 未启动或 IP 与预期不一致 | 服务启动失败且绝不绑定 `0.0.0.0`/公网；告警触发；恢复后自启 |
| PERF-07 | 100MB 边界附件、同步中途进程重启、GCP 出口流量/磁盘阈值 | 超限文件被拒绝或排除；无半截文件；阈值告警且不自动删除笔记 |

> 说明：`DOC-*` 的渲染验收必须在 Obsidian 中实际打开阅读视图并截图；仅解析 YAML 或文本比较不算通过。当前本机已验证 YAML 层面无误、Charts/Mermaid 语法已写，但未在 Android 真机验证。

## 5. 已核对的事实（建议同步进 SPEC §10）

- Windows 库路径：`H:\Obsidian`（已确认）。
- 密码目录：仓库内存在 `密钥` 目录，当前无文件；但 Obsidian 最近文件记录曾出现密码类/API 密钥类笔记路径，去向未确认，正式库上线前必须逐项核实并在 `.stignore` 干跑中验证。评审报告不包含任何密码或密钥内容。
- 库内容：以少量笔记、模板、示例、插件为主；属于“小库”。具体体积与文件数在部署前由 `du`/`find` 重新盘点，不采用会过期的静态数字。
- 本机 Obsidian 当前安装的第三方插件：Dataview、Excalidraw、Tasks、Templater、Charts、QuickAdd、Omnisearch；其中部分界面已做简体中文本地化。插件本体随 `.obsidian/plugins` 同步，`data.json` 不同步的影响见 REV-14。
- `obsidian-vault` 是空仓库；笔记不进入 GitHub 仓库或 Git 快照远端，符合 SPEC 的代码/数据分离原则。

## 6. 建议的 P0 完成定义（DoD）

以下全部满足后，才适合进入 MCP 实现验收或正式库接入：

1. `README.md`、`SPEC.md`、`docs/MIGRATION.md` 与脚本中的 `/etc/obsidian-hub/` 路径一致；地址/测试变量不再写死 GCP IP；README 测试数为 55 并标明实现状态。
2. `.stversions` 位置固定，并在 §2.2、§3.1、§3.2、§5、SYN-04/BAK-04 中一致。
3. `.stignore` 占位符已替换为实际目录 `密钥`，大小写不敏感规则与额外秘密模式已逐台干跑留证；历史密码/API 笔记去向已确认；如发现密码散落在普通笔记中，已移出或迁入密码管理器。
4. SPEC 已加入富文档与 AI 记忆约定（或明确本迭代不做，并列入待办而不是隐性跳过）；新增 `obsidian_validate_note` 及 DOC/MEM 测试要求已写入验收。
5. 跨端并发（MCP-21）与幂等崩溃窗口（MCP-22）语义已写清并有对应测试。
6. 恢复流程包含暂停 GCP Syncthing 与客户端；快照扫描在 `git add` 之前执行且有异地加密备份。
7. 健康检查鉴权、Tailscale ACL、只绑 Tailscale 地址的 `ss -lntup` 验收写入 SPEC 与测试记录。
8. `README.md` 中的“快速开始/一键迁移”若尚未演练通过，必须在文档中标注状态；脚本实际通过前不得作为验收依据。

---

**评审签署**：文档评审（AI 辅助）　|　**基线**：`26ba2f6`　|　**下一步**：作者修订 P0 → 复审 → 测试库实测。
