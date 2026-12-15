# 配置与热重载

Luban JSON 落在 `data/cfg`（`LUBAN_DATA_DIR`），运行时由 `internal/platform/cfg.Manager` 原子持有 `gen/cfg.Tables`。业务域通过 `cfg.Get` 闭包读**当前快照**，热更后无需重启进程。

## 表与限额

### `tbglobalconfig`（单例 `TbGlobalConfig`）

| 字段 | 用途 |
|------|------|
| `min_username_len` / `max_username_len` | `account` 注册用户名长度 |
| `max_friends` | `friends` 已接受好友上限（申请/接受前校验） |
| `max_mailbox_title_len` / `max_mailbox_body_len` | `mailbox` 标题/正文长度 |
| `max_mailbox_messages` | 每玩家邮件条数上限 |
| `default_list_limit` | friends / mailbox 列表默认 limit |
| `max_lobby_members` | `room` 大厅人数上限 |
| `max_chat_message_len` | 大厅聊天内容长度 |

### `tbitem`（多行 `TbItem`）

| 字段 | 用途 |
|------|------|
| `id` | 道具 id（唯一） |
| `name` | 展示名 |
| `max_stack` | `inventory` 发放时堆叠上限 |

加载时各表 `Validate()`：**任一字段非法或整表为空则拒绝**；`Manager.Reload` 失败时**保留旧表**（fail-closed）。`summary` 含 `item_count` 便于核对目录行数。

扩表：改 `data/cfg/*.json` + `gen/cfg`（有 Luban 时跑 `scripts/gen_luban.sh`），并补校验与域读取。

## 本机热更

```bash
export ADMIN_TOKEN=dev-admin
# 改 data/cfg/tbglobalconfig.json 后：
curl -sS -X POST "http://127.0.0.1:8008/admin/cfg/reload" \
  -H "X-Admin-Token: $ADMIN_TOKEN"
# → {"status":"reloaded","summary":{"max_friends":50,...}}
```

未设 `ADMIN_TOKEN` 时不暴露该路由。坏 JSON / 校验失败返回 500，进程继续用上一份配置。

## 可选文件监听

`CFG_WATCH=1` 时 bootstrap 对 `LUBAN_DATA_DIR` 启用 `fsnotify`（写 JSON 后约 200ms 去抖自动 `Reload`）。适合本机开发，或**各节点共享/同步同一配置目录**的集群。

## 集群（多节点）

每个进程各自持有内存表，读**本机** `LUBAN_DATA_DIR`。热更不会自动跨进程。

推荐做法（PR 规模内）：

1. **同步文件**到各节点同一路径（或挂只读共享卷 / 配置同步 agent）。
2. **逐节点**对健康口执行 `POST /admin/cfg/reload`（compose 示例：connector `18081`/`18082`、account `18083`、room `18084`/`18085`），或各节点开 `CFG_WATCH=1` 依赖文件变更自刷新。
3. 用响应里的 `summary` 核对关键限额是否一致；业务侧用 friends/mailbox 限额或大厅人数做 smoke。

尚未做：admin 一键广播 peer reload / 对象存储拉取。需要时再加 NATS 通知或 sidecar，保持本层「本地原子 Reload」契约不变。

## 域如何读 cfg

对照 `account.NewService(..., cfg.Get)`：构造注入 `func() *gencfg.Tables`，用例内每次调用取快照。`friends` / `mailbox` / `room` / `inventory`（读 `TbItem`）同模式。domain **不** import Pitaya，也**不**直接读环境变量。

单测：给 `atomic.Pointer[Tables]` 换指针即可模拟热更（见 `cfg_limits_test.go`、`inventory` 的 `TestGrantRespectsReloadMaxStack`）。

业务 smoke（单体，已 bind，非 `PITAYA_ENV=production`）：`inventory.grant` → `inventory.list` → `inventory.consume`；热更抬高 `max_stack` 后可再 grant。生产环境客户端 `grant` 返回 403，正式奖励应服务端调 `domain/inventory.Grant`。
