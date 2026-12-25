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
- [ ] 配置变更：改一台的 `LUBAN_DATA_DIR` 后对该节点 `POST /admin/cfg/reload`；用各节点 `GET /admin/cfg` 的 hash 核对。集群会写 etcd 并广播；运行中节点会 watch 快照，不必为一次漏广播而整批重启。

## 滚动顺序（建议）

一次只动一类角色，等该角色新副本就绪后再动下一类。

1. **account**（或其它需库 backend）  
   先保证共享库可连。SQLite 单卷不要水平扩。停旧副本前确认没有进行中的迁移。
2. **room**（及 `--kind group` 的独立 backend）  
   大厅成员在 etcd Groups，可逐台替换。实例房权威仍在 owner 进程内存；同一稳定 `serverId` 重启后会按 etcd 目录把本进程的 `roomId` 挂回，旧房不再永久 404。成员可能需要重新 `enter`（不做会话迁移）。滚动期间该副本未就绪时，指向它的目录查找会暂时失败。目录租约 TTL 为 2 分钟：同一 `serverId` 须在窗口内拉起，否则目录键过期，旧 `roomId` 按已下线处理。后续请求按 `roomId` 查目录；`exit`/`kick` 省略 `roomId` 时用会话当前实例房再查目录。可继续带创建时返回的 `serverId`，但必须与目录 owner 一致，过期后带旧 `serverId` 也立刻失败。详见 [multi-replica.md](./multi-replica.md)。
3. **connector**  
   客户端 sticky 到某一 frontend。先起新 connector，再对旧副本发 **SIGTERM**（不要用 SIGINT 当滚动信号）。

每台替换：

- [ ] 新进程 `GET /healthz` 为 `ok`（编排默认仍探这条）。
- [ ] 需要看依赖时再查 `GET /readyz`（集群 etcd/NATS，需库时 DB）。compose / BTA **不要**改成探 `/readyz`，除非同步改模板。
- [ ] 集群节点启动后 `GET /admin/cfg` hash 与同伴一致。

## 停旧副本（SIGTERM 排空）

对旧进程发 **SIGTERM**（`docker stop` / 编排停容器的默认信号）：

1. 打开 Pitaya session drain，frontend 停止接受新 TCP。
2. 新 handler / remote 返回 `server draining`（`PIT-DRAIN`）。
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
- [ ] 若滚动了 room：抽查实例房 create → enter/say（只带 `roomId`，或带与目录一致的 `serverId`）。
- [ ] 配置 hash 一致；无限流误关。

## 明确不做（本清单范围外）

- 不改 `deploy/bta/*.json`、compose 探针、Dockerfile `HEALTHCHECK`。
- 不把镜像改为打包 `configs/pitaya.yaml`。
- 不在这里做玩法切流或自动摘流量。
