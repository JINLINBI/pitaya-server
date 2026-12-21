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

未设 `ADMIN_TOKEN` 时不暴露该路由。坏 JSON / 校验失败返回 500，进程继续用上一份配置。单体不连 NATS，行为与从前相同。

## 可选文件监听

`CFG_WATCH=1` 时 bootstrap 对 `LUBAN_DATA_DIR` 启用 `fsnotify`（写 JSON 后约 200ms 去抖自动 `Reload`）。适合本机开发；集群里**只需改一个节点的文件并让该节点 Reload**（admin 或 watch），其余进程走下面的快照广播。

## 集群（多节点）

每个进程各自持有内存表。compose / 镜像默认把 `data/cfg` 打进各容器，**没有**共享配置卷，所以只通知「请再读本地盘」不够：peer 必须拿到**同一份已校验快照**。

集群进程启动时（`connector` / `room` / `account`）会连 `PITAYA_NATS_URL`，订阅 `pitaya.cfg.snapshot`。任一节点在 **admin reload 或 CFG_WATCH** 本地加载成功后：

1. 本机原子切换到新表（坏数据到不了这一步）。
2. 把当前目录下 `*.json` 与内容哈希发到 NATS。
3. 其他节点校验哈希与表；通过则切换内存表，并写回本机 `LUBAN_DATA_DIR`（便于该进程随后重启仍读到同一份）。校验失败 **fail-closed**：保留旧表，不写盘。
4. 应用远端快照时**不再向外广播**；本机 watch 若因写盘再次 Reload，哈希未变则不再发通知，避免回环。

因此热更步骤收成：

1. 把新 JSON 放到**任意一台**的 `LUBAN_DATA_DIR`（或只改那一台的文件）。
2. 对该节点 `POST /admin/cfg/reload`，或依赖该节点的 `CFG_WATCH=1`。
3. 用各节点响应 / 日志里的限额与哈希核对；也可用 friends/mailbox 限额或大厅人数做 smoke。

仍可逐节点 reload，但不再是集群一致性的前提。广播失败时本机表已经生效，admin 返回错误，可对同一节点再 POST 一次（未改文件也会重发快照）。

尚未做：etcd 持久化快照（后加入或广播窗口内宕机的节点仍读自己磁盘；重启前若已成功应用过，磁盘已写回）。需要时再加，保持本层「本地原子 Reload」契约不变。

单体 / standalone **不**订阅、不广播。

## 域如何读 cfg

对照 `account.NewService(..., cfg.Get)`：构造注入 `func() *gencfg.Tables`，用例内每次调用取快照。`friends` / `mailbox` / `room` / `inventory`（读 `TbItem`）同模式。domain **不** import Pitaya，也**不**直接读环境变量。

单测：给 `atomic.Pointer[Tables]` 换指针即可模拟热更（见 `cfg_limits_test.go`、`inventory` 的 `TestGrantRespectsReloadMaxStack`）。集群通知的单元证明见 `internal/platform/cfg` 的 `TestClusterNotifyAppliesSameSnapshot`（内存总线，不依赖真 NATS）。

业务 smoke（单体，已 bind，非 `PITAYA_ENV=production`）：`inventory.grant` → `inventory.list` → `inventory.consume`；热更抬高 `max_stack` 后可再 grant。生产环境客户端 `grant` 返回 403，正式奖励应服务端调 `domain/inventory.Grant`。
