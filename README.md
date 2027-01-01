# Obsidian Hub

A portable, self-hosted hub for Obsidian: multi-device sync plus an MCP server so AI agents can read and write your vault — without exposing it to the public internet.

一套可迁移的 Obsidian 中枢：多端同步 + MCP 服务，让 AI Agent 能读写你的知识库，且不暴露公网。

## Architecture / 架构

- **Syncthing** — syncs the vault between Windows, Android and an always-on hub (tailnet only, no relays/discovery).
- **Obsidian MCP server** — Go, standard library only, single binary. Binds only to the Tailscale address; bearer-token auth with read/write and read-only roles; no delete permission by default.
- **Git snapshots** — scheduled local snapshots of the vault for rollback, with secret scanning before commit.
- **Cloud-agnostic** — code in Git, data in `DATA_ROOT`, secrets in `/etc/obsidian-hub/secrets.env`. Runs on any Debian/Ubuntu systemd host; migrate with one command.

## MCP tools / 工具列表 (15)

`obsidian_status`, `obsidian_list_notes`, `obsidian_read_note`, `obsidian_search`, `obsidian_create_note`, `obsidian_append_note`, `obsidian_patch_note`, `obsidian_replace_text`, `obsidian_move_note`, `obsidian_delete_note`, `obsidian_backlinks`, `obsidian_tags`, `obsidian_recent`, `obsidian_list_conflicts`, `obsidian_validate_note`

Writes are idempotent, hash-checked (optimistic concurrency), path-traversal-safe, and audited. Content that looks like a credential is rejected.

## Quick start / 快速开始

```bash
git clone https://github.com/chenzhuo3/obsidian-hub.git && cd obsidian-hub
cp config/hub.env.example config/hub.env   # adjust DATA_ROOT / ports
sudo ./deploy/install.sh --config config/hub.env
sudo ./scripts/healthcheck.sh
```

Requirements: Debian/Ubuntu with systemd, Tailscale joined to your tailnet (MagicDNS name `obsidian-hub` recommended), Go toolchain for building the MCP server.

## Deployment & migration / 部署与迁移

See [docs/MIGRATION.md](docs/MIGRATION.md). Upgrades use versioned directories with a `current` symlink for one-step rollback; data directory is never touched.

## Security model / 安全模型

- Nothing binds to a public interface; Tailscale IP is auto-detected and startup fails closed.
- Secrets live outside the repo; snapshot commits are pre-scanned for credential-like content.
- Vault exclusions preset for secret folders, token-like filenames and plugin `data.json`.

## Spec / 规格

[SPEC.md](SPEC.md) contains the full specification and acceptance tests. [docs/格式与模板规范.md](docs/格式与模板规范.md) documents the vault layout for agents.

## License / 许可证

MIT — see [LICENSE](LICENSE).
