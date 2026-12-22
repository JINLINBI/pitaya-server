# 可观测性（健康检查 / 日志 / 计数）

进程在 `--health_port`（默认 `8008`）上同时提供存活与就绪探测。

## `/healthz` 与 `/readyz`

| 路径 | 含义 | 失败条件 |
|------|------|----------|
| `GET /healthz` | **进程存活**（liveness） | 尚未 `SetReady`（Pitaya 即将 `Start`） |
| `GET /readyz` | **依赖就绪**（readiness） | 未启动；集群下 etcd / NATS 不可达；`NeedDB` 进程（`monolith` / `account`，以及脚手架登记且 `NeedDB` 的独立 backend）DB ping 失败 |

`/healthz` 在依赖短暂故障时仍返回 `200 ok`，避免编排把还活着的进程杀掉。流量是否接入看 `/readyz`：成功 `{"status":"ready"}`，失败 503 且 `checks` 带原因。

### BTA / compose 兼容

现有模板与脚本继续探测 **`/healthz`**：

- BTA：`health_path=/healthz`，`container_port=8008`（**不要**改成 `/readyz`，除非同步改模板）
- 根 `Dockerfile` `HEALTHCHECK`、compose `wait_healthy.sh` 同样走 `/healthz`

本切片**不改** `deploy/bta/*.json` 与 compose。新探针用 `/readyz` 即可。

本机或已启动进程上可用：

```bash
# 默认 http://127.0.0.1:8008；集群可设 OBS_BASE 或 OBS_URLS
make obs-check
```

脚本会检查 `/healthz`、`/readyz` 与 `/metrics` 三个薄计数名。

## 请求日志

Pitaya handler / remote 钩子对每次请求打一行 JSON：`server_id`、`route`、`request_id`、`duration_ms`、失败时 `error`；会话已 Bind 时带 `uid`。`request_id` 优先沿用 Pitaya 上下文里的请求 ID，便于把一次调用在日志里串起来。

## 薄计数

`GET /metrics`（同一健康口）暴露：

- `pitaya_bind_total`：`connector.bind`
- `pitaya_join_total`：`room.join`
- `pitaya_rpc_errors_total`：handler 返回 error

## 管理端点（需 `ADMIN_TOKEN`）

请求头 `X-Admin-Token`。未设 token 时不挂载。

```bash
# 当前配置哈希与摘要
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/admin/cfg

# 本进程会话 dump（frontend / 单体上才有玩家 TCP 会话）
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/admin/sessions

# pprof
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/debug/pprof/
```

会话 dump 含 `id` / `uid` / `remote_addr` 与会话 data；键名含 token / password / secret / jwt 等的字段会替换为 `[redacted]`。集群 backend 通常没有玩家 TCP 会话，列表可能为空。
