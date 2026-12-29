# 可观测性（健康检查 / 日志 / 计数）

进程在 `--health_port`（默认 `8008`）上同时提供存活与就绪探测。

## `/healthz` 与 `/readyz`

| 路径 | 含义 | 失败条件 |
|------|------|----------|
| `GET /healthz` | **进程存活**（liveness） | 尚未 `SetReady`（Pitaya 即将 `Start`） |
| `GET /readyz` | **依赖就绪**（readiness） | 未启动；集群下 etcd / NATS 不可达；`NeedDB` 进程（`monolith` / `account`，以及脚手架登记且 `NeedDB` 的独立 backend）DB ping 失败 |

`/healthz` 在依赖短暂故障时仍返回 `200 ok`，避免编排把还活着的进程杀掉。流量是否接入看 `/readyz`：成功 `{"status":"ready"}`，失败 503 且 `checks` 带原因。

集群进程启动时创建一组 etcd 客户端与 NATS 连接，后续 `/readyz` 复用它们，进程退出时关闭。不要在每次探测时新建一对连接。

### BTA / compose 兼容

现有模板与脚本继续探测 **`/healthz`**：

- BTA：`health_path=/healthz`，`container_port=8008`（**不要**改成 `/readyz`，除非同步改模板）
- 根 `Dockerfile` `HEALTHCHECK`、compose `wait_healthy.sh` 同样走 `/healthz`

本切片**不改** `deploy/bta/*.json` 与 compose。新探针用 `/readyz` 即可。

本机或已启动进程上可用：

```bash
# 默认 http://127.0.0.1:8008；集群可设 OBS_BASE 或 OBS_URLS
# /metrics 与其它管理端点一样需要 ADMIN_TOKEN
export ADMIN_TOKEN=dev-admin
make obs-check
```

脚本会检查 `/healthz`、`/readyz`；`/metrics` 需带 `X-Admin-Token`。未设 `ADMIN_TOKEN` 时进程不挂载 `/metrics`。

## 请求日志

Pitaya handler / remote 钩子对每次请求打一行 JSON：`server_id`、`route`、`request_id`、`duration_ms`、失败时 `error`；会话已 Bind 时带 `uid`。`request_id` 优先沿用 Pitaya 上下文里的请求 ID，便于把一次调用在日志里串起来。

## 薄计数

`GET /metrics`（同一健康口，需 `ADMIN_TOKEN`）暴露：

- `pitaya_bind_total`：`connector.bind`
- `pitaya_join_total`：`room.join`
- `pitaya_rpc_errors_total`：本机 handler 返回 error，以及集群 frontend 上 RPC **传输**失败（超时、NATS 错误、客户端未运行）。backend 已返回的业务 error 仍只在实际执行 handler 的进程上计数，避免同一请求被 frontend 再加一次。
- `pitaya_cfg_disk_pending`：内存已应用集群配置快照但磁盘尚未同步时为 `1`（见 [cfg-hot-reload.md](./cfg-hot-reload.md)）。
- `pitaya_internal_rpc_errors_total{route}`：`checkbind` / `clearinstbind` / `bind_check` 的 handler 错误或 frontend 传输失败次数。

## 管理端点（需 `ADMIN_TOKEN`）

请求头 `X-Admin-Token`。未设 token 时不挂载（含 `/metrics`）。

```bash
# 当前配置哈希与摘要
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/admin/cfg

# 运维快照：配置磁盘滞后、room 目录租约/uncertain、会话复查、内部 RPC 失败计数
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/admin/ops
# 字段含义、宽限期、分区行为与人工清理边界见 instance-room-ops.md

# 本进程会话 dump（frontend / 单体上才有玩家 TCP 会话）
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/admin/sessions

# 薄计数
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/metrics

# pprof
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/debug/pprof/
```

会话 dump 含 `id` / `uid` / `remote_addr` 与会话 data。`GET /admin/sessions` 仍须 `ADMIN_TOKEN`。脱敏不只看键名：键名含 token / password / secret / jwt 等会替换为 `[redacted]`；键被改名或嵌套时，形如 JWT、`Bearer ` 前缀、bcrypt 哈希或 PEM 私钥的值同样替换。嵌套 map / 切片，以及看起来像 JSON 对象或数组的字符串，会继续往里扫。集群 backend 通常没有玩家 TCP 会话，列表可能为空。

Pitaya `SessionPool` **没有**列出全部会话的公开方法。dump 使用公开的 `GetSessionCount` + `GetSessionByID` 按递增 ID 扫描（关闭的 ID 会留空洞）。这依赖当前实现里 frontend 会话 ID 从 1 递增；若 Pitaya 以后改分配策略，列表可能不全。扫描方式不放松脱敏。

## 实例房运维（集群 room / connector）

`room` 进程的 `/admin/ops.room.locator` 含租约 TTL、owner 离线宽限期（秒）与 `uncertain_rooms` / `pending_reattach` / `has_lost_groups`。`connector` 看 `session_recheck` 与 `internal_rpc_errors`。发布后应监控哪些字段、etcd 分区时清理为何暂停、以及何时用手工脚本清理无索引残留 Group，见 [instance-room-ops.md](./instance-room-ops.md)。
