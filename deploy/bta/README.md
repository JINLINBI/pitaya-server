# BTA 应用模板（本仓库为权威源）

本目录 JSON 是 **backend-tool-assistant（BTA）** 部署 Pitaya 的应用模板。助手侧不再内嵌 Pitaya 模板；通过 `app_preset_dir` 导入即可。

多副本运营心智（Memory vs etcd Groups、sticky frontend、扩容边界、稳定 `server.ID`）见仓库根 [docs/multi-replica.md](../../docs/multi-replica.md)。

## 包含模板

| 文件 | `id` | 用途 |
|------|------|------|
| `pitaya-server.json` | `pitaya-server` | 单体（monolith），hostPort `38080→3250` |
| `pitaya-server-cluster.json` | `pitaya-server-cluster` | 集群：connector×2 + account×1 + room×2；临时 etcd/nats |

健康口：`container_port=8008`，`health_path=/healthz`。集群 connector 宿主机端口与本地 compose 一致：`38080` / `38081`。

### 集群规模矩阵（与 docs/multi-replica.md 一致）

| 角色 | 本模板 | 可否水平扩展 | 说明 |
|------|--------|--------------|------|
| **connector** | ×2（`node_id` 1/2） | 是 | 客户端 sticky 到同一 frontend；push 经 NATS |
| **room** | ×2（`room`=`node_id` 10，`room-11`=`node_id` 11） | 是（大厅） | 依赖 etcd Groups；稳定 `--node_id` |
| **account** | ×1（`node_id` 5） | **否**（SQLite） | 换 Postgres/MySQL 共享库前保持 `replicas: 1` |

BTA 物化时由 `server_type` / `node_id` 生成容器参数 `--type` / `--node_id`（覆盖镜像默认 CMD），从而得到稳定 Pitaya `server.ID`（如 `room-10`）。集群模板另注入 `PITAYA_REQUIRE_STABLE_SERVER_ID=1`，缺稳定 ID 时启动失败。

本地 compose 仍可用 `make verify`（默认 room×1）与 `make verify-dual-room`（叠加 `docker-compose.dual-room.yml`）作为旁路证明；**不要**改单体 `pitaya-server.json`。

## 让助手导入

在 BTA 的 `configs/config.yaml`（或等价配置）中指向本目录的**绝对路径**（或助手机器上的 checkout 路径）：

```yaml
app_preset_dir: /path/to/pitaya-server/deploy/bta
# 默认 missing_only：已有同 id 自定义模板则跳过
# app_preset_dir_import_mode: always
# app_preset_dir_strict: false
```

也可用环境变量：

```bash
export ASSISTANT_APP_PRESET_DIR=/path/to/pitaya-server/deploy/bta
```

本地开发示例（两仓并列 checkout）：

```yaml
app_preset_dir: ../pitaya-server/deploy/bta
```

也可在 UI **应用模板 → 导入 JSON**，逐个选本目录下的文件。

## 验收（BTA sandbox 部署后）

用本仓 CLI（集群加 `--cluster`）。把 `<public_host>` 换成 sandbox 公网主机：

```bash
# 跨 frontend：两台 connector 各一客户端，验证 lobby 广播
go run ./cmd/client --addr <public_host>:38080 --user alice --password secret --register --cluster \
  --send "hello CROSS"
go run ./cmd/client --addr <public_host>:38081 --user bob --password secret --register --cluster \
  --expect-push CROSS --timeout 30
```

期望：

- 两 connector hostPort（`38080` / `38081`）均可注册 / bind / join。
- 跨 frontend 能收到 lobby push（etcd Groups + NATS）。
- 双 room 已启用时，`join` / `message` 可能落到不同 room 进程，成员与广播仍一致。
- 同一用户应 sticky 连同一 connector；第二台 bind 同 uid 会踢旧会话（unique session）。

本地对等烟雾（需 Docker）：

```bash
make verify            # connector×2 + room×1
make verify-dual-room  # + room-11，健康口含 :18085
```

## 注意

- `gitlab_project` 默认为占位 `demo/pitaya-server`；对接真实流水线时改成可达 GitLab 路径。
- 沙盒 JWT 字面量仅供 demo；生产请改 `AUTH_JWT_SECRET`。
- account 的 `DATABASE_*` 仍指向容器内 SQLite；**勿**在 UI 里把 account `replicas` 调到 >1。
- 改启动参数 / 健康路径 / 环境变量名时，请同步改本目录 JSON 与根 `Dockerfile` / `docker-compose.yml`。
