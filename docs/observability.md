# 可观测性（健康检查 / 日志 / 计数）

进程在 `--health_port`（默认 `8008`）上同时提供存活与就绪探测。

## `/healthz` 与 `/readyz`

| 路径 | 含义 | 失败条件 |
|------|------|----------|
| `GET /healthz` | **进程存活**（liveness） | 尚未 `SetReady`（Pitaya 即将 `Start`） |
| `GET /readyz` | **依赖就绪**（readiness） | 未启动；集群下 etcd / NATS 不可达；`NeedDB` 进程（`monolith` / `account`）DB ping 失败 |

`/healthz` 在依赖短暂故障时仍返回 `200 ok`，避免编排把还活着的进程杀掉。流量是否接入看 `/readyz`：成功 `{"status":"ready"}`，失败 503 且 `checks` 带原因。

### BTA / compose 兼容

现有模板与脚本继续探测 **`/healthz`**：

- BTA：`health_path=/healthz`，`container_port=8008`（**不要**改成 `/readyz`，除非同步改模板）
- 根 `Dockerfile` `HEALTHCHECK`、compose `wait_healthy.sh` 同样走 `/healthz`

本切片**不改** `deploy/bta/*.json` 与 compose。新探针用 `/readyz` 即可。

## 请求日志

Pitaya handler / remote 钩子对每次请求打一行 JSON：`server_id`、`route`、`duration_ms`、失败时 `error`；会话已 Bind 时带 `uid`。

## 薄计数

`GET /metrics`（同一健康口）暴露：

- `pitaya_bind_total`：`connector.bind`
- `pitaya_join_total`：`room.join`
- `pitaya_rpc_errors_total`：handler 返回 error

## pprof

设置 `ADMIN_TOKEN` 后可用，请求头 `X-Admin-Token`：

```bash
curl -sS -H "X-Admin-Token: $ADMIN_TOKEN" http://127.0.0.1:8008/debug/pprof/
```

未设 token 时不挂载 `/debug/pprof/`。
