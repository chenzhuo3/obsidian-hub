# Obsidian Hub 迁移手册

目标：中枢从一台机器换到另一台机器（谷歌云 → 腾讯云/华为云/AWS/Oracle/家里小主机），
电脑、手机、Agent 的使用方式不变，停机时间控制在一次最终同步之内。

## 为什么容易迁

- 代码、数据、秘密三分离：代码在 Git，数据在 `DATA_ROOT`，秘密在 `/etc/obsidian-hub/secrets.env`。
- 不依赖云厂商 API、元数据、专有磁盘或网络；新机只需 Debian/Ubuntu + systemd + Tailscale。
- 地址稳定：Agent 认 Tailscale MagicDNS 名 `obsidian-hub`，不认某台机器的 IP。
- 身份可带走：Syncthing 设备证书随身份包迁移，电脑/手机不用重新配对（只需更新设备地址）。
- 版本可回滚：`/opt/obsidian-hub/releases/<版本>` + `current` 软链，旧机数据保留一周。

## 迁移前检查

1. 新机已加入同一 Tailscale 网络，能 SSH 登录。
2. 新机已 clone 本仓库并准备好 `config/hub.env`（`HUB_TS_IP` 留空自动探测）。
3. 新机磁盘空间 ≥ 旧机 `DATA_ROOT` 占用 × 1.5。
4. 电脑与手机都在线且同步完成，无冲突文件。
5. 选在不用笔记的时段；迁移期间不要编辑笔记。

## 一键迁移（旧机执行）

```bash
sudo ./scripts/migrate.sh --to <新机Tailscale名或100.x IP> --config config/hub.env
```

脚本依次：停 MCP 写入 → 等你确认最终同步 → 停 Syncthing → 打包（数据包+身份包+哈希）→
rsync 到新机 → 新机恢复 → 新机安装 → 健康检查。

## 人工收尾（脚本会提醒）

1. 把旧机 `/etc/obsidian-hub/secrets.env` 与 `tokens.json` 安全转移到新机同一路径，权限 640 root:obsidian；
   不走聊天、邮件明文。转移后在新机 `sudo systemctl enable --now obsidian-mcp.service`。
2. Tailscale 后台：旧机改名或下线，新机改名为 `obsidian-hub`。
3. 电脑/手机 Syncthing 里把中枢设备地址更新为新机 Tailscale 地址
   （`tcp://<新机100.x>:22000`）；设备 ID 不变，不用重新配对。
4. 验证：电脑改一篇测试笔记 → 手机与新机 60 秒内一致；Agent 用原 MCP 地址调用成功。

## 回滚

- 新机验证失败：旧机重新 `systemctl start obsidian-syncthing obsidian-mcp`，
  Tailscale 名字改回旧机，电脑/手机地址改回旧机。数据以旧机为准。
- 迁移后一周内不删旧机数据；确认稳定后再停用旧机。

## 演练清单（每季度或换云前做一次）

- [ ] 用测试库在临时机器完整走一遍迁移，记录耗时。
- [ ] 备份包哈希校验通过，身份包权限 600。
- [ ] 新机健康检查全绿，无公网监听。
- [ ] 电脑/手机/Agent 三方验证通过。
- [ ] 回滚路径验证可用。
