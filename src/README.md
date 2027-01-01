# MCP 服务源码

Go 单二进制实现（仅标准库），构建：`cd src && go build -o ../bin/obsidian-mcp .`（bin/ 不进仓库）。

接口、工具、权限、并发与幂等要求以仓库根目录 `SPEC.md` 第 4 节为准；
验收以 `SPEC.md` 第 9 节为准（MCP-01~26、MEM-01~04、DOC-01~10 等），
自动化测试在 `src/*_test.go`（`go test ./...`），三端同步/渲染类条目待部署后真机验收。

配置经环境变量注入：`OBSIDIAN_VAULT_DIR`、`OBSIDIAN_STATE_DIR`、
`OBSIDIAN_BIND_ADDR`（部署时设为探测到的 Tailscale 地址，拒绝绑 0.0.0.0）、
`OBSIDIAN_TOKENS_FILE`（默认 /etc/obsidian-hub/tokens.json，只存令牌哈希）、
`OBSIDIAN_EXCLUDE_PREFIXES`、可选 `OBSIDIAN_SYNCTHING_URL`/`OBSIDIAN_SYNCTHING_API_KEY`。
