# 滚动发布清单

本文是运维核对清单，不改 compose、BTA 模板、镜像打包，也不把编排探针从 `/healthz` 改到 `/readyz`。限流与 SIGTERM 排空已可用，滚动时按下面顺序做。

相关说明：[drain-and-limits.md](./drain-and-limits.md)、[observability.md](./observability.md)、[multi-replica.md](./multi-replica.md)、[cfg-hot-reload.md](./cfg-hot-reload.md)。

## 发布前

- [ ] 所有副本 `AUTH_JWT_SECRET` 一致，且不是默认 `dev-change-me`。
- [ ] 集群进程都有 `PITAYA_ETCD_ENDPOINTS` / `PITAYA_NATS_URL`；多副本打开 `PITAYA_REQUIRE_STABLE_SERVER_ID=1`，且每个副本 `PITAYA_SERVER_ID` 唯一。
- [ ] 需要热更或刮 `/metrics` 时设置 `ADMIN_TOKEN`；`/metrics` 请求带 `X-Admin-Token`。
- [ ] 确认限流仍开启（除非明确 `RATE_LIMIT_DISABLED=1`）：`RATE_LIMIT_REGISTER` / `LOGIN` / `CHAT` 与 `RATE_LIMIT_WINDOW`。多 connector / 多 room 时计数在**本进程内存**，滚动期间单副本限额仍生效。
- [ ] `DRAIN_TIMEOUT`（默认 `15s`）略小于编排的停止宽限期（K8s `terminationGracePeriodSeconds`、compose `stop_grace_period`）。
- [ ] 需要库的进程（`account`、单体、`NeedDB` 的独立 `--type`）迁移已应用到目标版本：`make migrate-status`。
- [ ] 配置变更：改一台的 `LUBAN_DATA_DIR` 后对该节点 `POST /admin/cfg/reload`；用各节点 `GET /admin/cfg` 的 hash 核对。集群会写 etcd 并广播；运行中节点会 watch 快照，不必为一次漏广播而整批重启。reload 报磁盘已修复时，重新修改文件后再 reload 一次。

## 内部 RPC 依赖

集群进程之间有三条内部 RPC，都不是客户端路由。被调用方缺失或不可用时，调用方按失败处理。

| RPC | 调用方 → 提供方 | 用途 | 不可用时 |
|-----|----------------|------|----------|
| `account.account.checkbind` | connector、room、全部独立 backend（需库与无库）→ account | `connector.bind`、业务路由和 frontend 定期复查账户 | bind 与业务路由返回 `503`，会话不踢 |
| `connector.session.clearinstbind` | room → 全部 connector | `room.kick` 清掉目标会话的实例房绑定 | 目标已退组，`kick` 返回错误 |
| `room.bind.check` | account → 实例房 owner room | `roominvite.invite` 与 `party.enter` 确认绑定未被撤销 | 邀请与绑队失败 |

`connector.session.clearinstbind` 和 `room.bind.check` 只在 `room` 模块开启时注册。只有 account 查本进程账户库；脚手架登记的独立 backend 无论是否需库，都依赖 account 的 `checkbind`。

## 滚动顺序（建议）

一次只动一类角色，等该角色新副本就绪后再动下一类。原则是**先升级 RPC 提供方，再升级调用方**。

以下顺序适用于现有 account 已提供 `account.account.checkbind` 的集群：

1. **connector**  
   全部 connector 先具备 `connector.session.clearinstbind`，并认识 `inst_leave_room_ids`。先起新 connector，再对旧副本发 **SIGTERM**（不要用 SIGINT 当滚动信号）。客户端会重连并重新 `connector.bind`。
2. **room** 与独立 backend  
   新 room 的 `kick` 此时能调到新 connector，并开始提供 `room.bind.check`。大厅成员在 etcd Groups，可逐台替换。实例房须用同一稳定 `serverId` 在 2 分钟租约内拉起，才能按目录恢复；该副本未就绪时，指向它的请求暂时失败。仍绑定且在组内的成员可继续 `say` / `exit`，房主可继续 `kick`。详见 [multi-replica.md](./multi-replica.md)。需库与无库的独立 backend 都只调用 `checkbind`，在这一步替换；需库的独立 backend 先确认其数据库可连且迁移已完成。
3. **account**  
   新 account 调用 `room.bind.check` 时，全部 room 已能回答。先保证共享库可连，SQLite 单卷不要水平扩，停旧副本前确认没有进行中的迁移。account 停机期间，bind 与依赖 `checkbind` 的业务路由会返回 `503`。

现有 account 还没有 `account.account.checkbind` 时，三条依赖首尾相接，单轮滚动无法同时满足。可先把 account 升到已提供 `checkbind`、尚未调用 `room.bind.check` 的中间版本，再按上面顺序滚动；或安排停机窗口整体替换。

若某次发布不兼容地改动了 `checkbind` 的响应，需要先让 account 同时兼容新旧调用方，再按上面顺序滚动。回滚按相反顺序：account → room 与独立 backend → connector。

跨版本混跑期间：

- 在旧版 room 上加入大厅的玩家没有 `lobby_joined`，请求落到新版 room 时需要重新 `room.join` 才能发言。
- 旧版 connector 和旧版 room 只认 `inst_leave_room_id`，因此 connector 要先于 room 升级。
- 新增配置表（含 `tbshop.json`）要在升级任何进程之前写进集群快照 `pitaya/cfg/snapshot`。每个进程启动时都会加载并校验该快照，对应模块开启而快照缺表时，新进程无法启动。

每台替换：

- [ ] 新进程 `GET /healthz` 为 `ok`（编排默认仍探这条）。
- [ ] 需要看依赖时再查 `GET /readyz`（集群 etcd/NATS，需库时 DB）。compose / BTA **不要**改成探 `/readyz`，除非同步改模板。
- [ ] 集群节点启动后 `GET /admin/cfg` hash 与同伴一致。

## 停旧副本（SIGTERM 排空）

对旧进程发 **SIGTERM**（`docker stop` / 编排停容器的默认信号）：

1. 打开 Pitaya session drain，frontend 停止接受新 TCP。
2. 新 handler / remote 返回 `server draining`（`PIT-DRAIN`），包括 `account.account.checkbind` 与 `room.bind.check`。`sys.pushsession` 和 `connector.session.clearinstbind` 仍放行。
3. 等待 in-flight，上限 `DRAIN_TIMEOUT`。
4. frontend 关闭剩余会话后退出。

- [ ] 使用 SIGTERM，而不是 `kill -9`。
- [ ] 宽限期 ≥ `DRAIN_TIMEOUT`。
- [ ] 排空期间注册 / 登录 / 聊天限流仍按进程生效；客户端可能看到 `429 rate limited` 或聊天 `onError`。
- [ ] 旧 connector 退出后，客户端重连到仍存活的 frontend，并重新 `connector.bind`。

本地核对：

```bash
DRAIN_TIMEOUT=15s AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250
kill -TERM <pid>
```

## 发布后

- [ ] `GET /healthz` 全副本 `ok`。
- [ ] 抽查 `/readyz`；刮 `/metrics` 时带 `X-Admin-Token`。
- [ ] 跨 frontend 走一遍登录、bind、大厅发言（本地可用 `make cluster-smoke`，假定集群已 up）。
- [ ] 若滚动了 room：抽查实例房 create → enter/say → kick（只带 `roomId`，或带与目录一致的 `serverId`），并抽查 `roominvite.invite` 或 `party.enter`。
- [ ] 配置 hash 一致；无限流误关。

## 明确不做（本清单范围外）

- 不改 `deploy/bta/*.json`、compose 探针、Dockerfile `HEALTHCHECK`。
- 不把镜像改为打包 `configs/pitaya.yaml`。
- 不在这里做玩法切流或自动摘流量。
