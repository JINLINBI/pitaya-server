# pitaya-server

个人游戏服务器框架（[Pitaya](https://github.com/topfreegames/pitaya) + GORM + Luban 配置热更）。

提供：**账户注册/登录（JWT）**、**connector 绑会话**、大厅聊天、**邮箱 / 好友 / 背包 / 商店 / 好友邀请进房 / 组队示例玩法**，以及单体 / 集群（connector × N + account + room）部署。样例玩法可用运行时配置关闭，缺省全部开启。

约定见 [CLAUDE.md](./CLAUDE.md)。新增业务照抄 [docs/adding-a-service.md](./docs/adding-a-service.md)。

## 一键验收（推荐）

集群是默认验收路径：

```bash
make verify
# 等价：docker compose up -d --build → 等健康口 → scripts/cluster_smoke.sh
```

常用运维：

| 命令 | 作用 |
|------|------|
| `make up` | 构建并后台启动集群 |
| `make down` | 停止容器 |
| `make rebuild` | 强制重建并重启 |
| `make logs` / `make ps` | 看日志 / 状态 |
| `make wait-healthy` | 轮询 `18081–18084/healthz` |
| `make cluster-smoke` | 仅烟雾（假定已 up；含跨 frontend 广播） |
| `make verify-dual-room` | 双 room 叠加 compose + 跨 frontend 烟雾 |
| `make verify-instance-room` | 实例房（双 room + 跨 frontend enter/重进/say/kick） |
| `make test` | `go test ./...` |
| `make new-service NAME=...` | 生成并挂载业务骨架（默认挂 `account`；`TYPE=` 登记独立 backend；`KIND=group` 为 room 风格模板；`LUBAN=1` 额外生成 Luban 表） |
| `make obs-check` | 本机检查 `/readyz` 与需 `ADMIN_TOKEN` 的 `/metrics`（compose 仍探 `/healthz`） |
| `make up-postgres` / `make up-mysql` | 默认 SQLite 集群之上叠加 Postgres 或 MySQL（account 改连共享库） |
| `make migrate-up` / `migrate-down` / `migrate-status` | 版本化迁移 |
| `make sqlite-backup` / `sqlite-restore` | SQLite 备份 / 恢复 |
| `make clean` | down -v + 清理 bin |

CI 的 `cluster-smoke` 任务会拉起双 room compose 集群，运行双 room 与实例房烟雾。`CLUSTER_SMOKE_UP=0 make dual-room-smoke` 复用已启动的集群。

可选：复制 `.env.example` 为 `.env`，统一改 `AUTH_JWT_SECRET`（所有服务必须一致）。

## 模块开关

商店、邮箱、好友、背包、房间等样例可按配置关闭。代码仍在静态二进制里，启动时决定是否注册路由；没有热插拔或 `.so` 插件。

缺省（配置段或环境变量都不写）保持当前行为：全部样例开启。`account`、`connector.bind`、JWT、配置热更、`/healthz` `/readyz` 与 admin 始终开启。

在 [`configs/pitaya.yaml`](./configs/pitaya.yaml) 写：

```yaml
modules:
  shop: false
  mailbox: false
```

也可用环境变量覆盖 YAML，例如 `PITAYA_MODULE_SHOP=0`。当前镜像未打包该 YAML 时，用 `PITAYA_MODULE_*` 即可。集群各进程必须使用同一套开关。

可关闭模块：`mailbox`、`friends`、`inventory`、`shop`、`roominvite`、`party`、`room`（大厅聊天 + 实例房）。`make new-service` 生成的服务会登记进同一套开关，缺省开启。

依赖（调用方开启而依赖关闭则**启动失败**，不会悄悄打开依赖）：

| 模块 | 需要 |
|------|------|
| `shop` | `inventory` |
| `roominvite` | `room` 与 `friends` |
| `party` | `room` |
| `mailbox` | 无启动依赖。可与关闭的 `inventory` / `friends` 同时开启 |

`mailbox` 在 `inventory` 关闭时仍注册：无附件 send / list / markread 可用；附件 send 与 claim 失败（`inventory unavailable`）。`friends` 关闭时仍可发给自己；发给其他玩家拒绝（`friends unavailable`）。集群 `--type room` 在 `room` 关闭时启动失败。独立 `--type` 在其应当服务的模块全部关闭时同样启动失败，避免空健康进程。`account` / `connector` / `monolith` 在样例模块全关时仍可启动，因为账户、绑会话与平台口始终开启。

未知模块名或把 `account` / `connector` 写入开关也会启动失败。依赖不一致不会自动打开被关模块。关闭模块后，调用其路由应表现为未知路由。关闭模块**不会**删表，迁移仍会执行。完整开关表、环境变量与 Luban 表规则见 [docs/config.md](./docs/config.md)；新服务登记见 [docs/adding-a-service.md](./docs/adding-a-service.md)。

## 房间与会话运维

多副本运营（Memory/etcd Groups、frontend sticky、扩容与验收）见 [docs/multi-replica.md](./docs/multi-replica.md)，发布顺序见 [docs/rolling-release.md](./docs/rolling-release.md)。

- **大厅：** 成功 `room.join` 在会话记录 `lobby_joined`，`room.message` 要求该标记且玩家仍在 `lobby`。集群中没有 `roomId` 和 `serverId` 的请求发往服务发现 map 遍历到的第一个 room 副本。
- **重复进房：** 已绑定且仍在组内的玩家在同一会话再次 `room.enter` 或 `room.join` 幂等成功。
- **会话同步：** 集群中会话状态推回 connector 失败时请求失败。解绑推送失败会撤销该绑定；集群 account 的邀请与绑队经 `room.bind.check` 向 owner 确认，owner 无法回答时拒绝。
- **leftover 成员：** 回滚退组失败的房间记在 `inst_leave_room_id` 与 `inst_leave_room_ids`，断线时全部补退。owner 同时在后台重试退组，期间 leftover 成员不占人数、不收广播。
- **踢人：** `room.kick` 清掉目标会话绑定，集群中经 `connector.session.clearinstbind` 完成。退组后的步骤失败时可重试同一 `kick`；目标已成功重新进房时返回 `409`。
- **禁用账户：** 账户禁用或缺失的会话会被踢下线并退组，frontend 每 30 秒复查在线会话。集群中 account 以外的进程经 `account.account.checkbind` 复查；查库或 RPC 失败只拒绝请求（`503`）。
- **重启：** 集群 room owner 以同一 `serverId` 在 2 分钟租约内重启后恢复实例房。仍绑定且在组内的成员可继续 `say` / `exit`，房主可继续 `kick`；其他成员需重新 `enter`。
- **租约清理：** 集群中超过 2 分钟未回来的 owner 目录键过期，按 `roomId` 的请求立刻失败。owner 连续 4 分钟不在服务发现中后，后台清理它留下的 `inst:{roomId}` Group 和未挂租约的旧目录键。

## 本地单体（开发）

```bash
export AUTH_JWT_SECRET=dev-secret
export ADMIN_TOKEN=dev-admin   # 可选：开启 POST /admin/cfg/reload

go run ./cmd/server --type monolith --port 3250

# 注册 + 登录 + 绑会话 + 进大厅
go run ./cmd/client --addr 127.0.0.1:3250 --user alice --password secret --register
```

无密码 demo 登录（仅开发，`ALLOW_DEMO_LOGIN=1`）。演示会话的 UID 为 `demo:<username>`，不会与真实 `player_id` 重合；集群下 connector 与各 backend 都要开启 `ALLOW_DEMO_LOGIN`，演示会话才能跳过账户复查：

```bash
ALLOW_DEMO_LOGIN=1 go run ./cmd/server --type monolith --port 3250
go run ./cmd/client --addr 127.0.0.1:3250 --user alice
```

## 配置热更（Luban JSON）

数据目录默认 `data/cfg`（`LUBAN_DATA_DIR` 可改）。`TbGlobalConfig` 含账号长度、好友/邮箱/大厅/实例房限额与商店起始货币；`TbShop` 为商店目录。域通过 `cfg.Get` 读快照。修改 JSON 后：

```bash
curl -sS -X POST http://127.0.0.1:8008/admin/cfg/reload \
  -H "X-Admin-Token: $ADMIN_TOKEN"
# 成功返回 hash + summary；坏数据 fail-closed（保留旧表）
curl -sS http://127.0.0.1:8008/admin/cfg \
  -H "X-Admin-Token: $ADMIN_TOKEN"
```

可选 `CFG_WATCH=1` 监听目录自动 Reload。集群下任一节点本地 reload 成功后会写入 etcd 并经 NATS 广播同一份快照；peer 校验通过后写回本机 JSON，并删除快照中不存在的本地表文件。后加入节点启动时拉取当前快照。落盘失败时内存仍切换到新快照，后台会重试落盘；磁盘过期期间 `POST /admin/cfg/reload` 先补写磁盘并返回错误，不发布，修复后需重新修改文件再 reload。`shop` 开启时缺少 `tbshop.json` 会拒绝加载。详见 [docs/cfg-hot-reload.md](./docs/cfg-hot-reload.md)。

表代码：`gen/cfg`；策划源与生成脚本见 `configs/luban`、`scripts/gen_luban.sh`（需 .NET + Luban）。

## 本地集群（手动）

```bash
make up && make wait-healthy

# 集群需 --cluster：客户端发三元组路由（account.account.* / room.room.*）
go run ./cmd/client --addr 127.0.0.1:38080 --user alice --password secret --register --cluster
go run ./cmd/client --addr 127.0.0.1:38081 --user bob --password secret --register --cluster
```

健康口：connector `18081`/`18082`，account `18083`，room `18084`（`verify-dual-room` 时第二 room `18085`）。`/healthz` 为进程存活（BTA / compose 继续用此路径）；依赖就绪见 `/readyz`。详见 [docs/observability.md](./docs/observability.md)。

账户与邮箱数据默认在 **account** 服务 SQLite 卷；connector / room 不连库。account **勿**水平扩展，除非先换共享 DB。Postgres / MySQL 见 [docs/db-load-layer.md](./docs/db-load-layer.md)（`make up-postgres` / `make up-mysql`）。库表由版本化迁移维护，不再依赖启动时 AutoMigrate。SQLite 备份见 [docs/sqlite-backup.md](./docs/sqlite-backup.md)。SIGTERM 排空与注册/登录/聊天限流见 [docs/drain-and-limits.md](./docs/drain-and-limits.md)。

## 启动参数

| 参数 | 说明 |
|------|------|
| `--type` | `monolith` / `connector` / `room` / **`account`**；也可用脚手架登记的独立 backend |
| `--port` | TCP 监听（仅 frontend） |
| `--node_id` | 节点编号（BTA） |
| `--health_port` | 默认 `8008`，`/healthz`（存活）、`/readyz`（就绪）、`/metrics` |
| `--config` | Pitaya YAML 路径（默认 `PITAYA_CONFIG` 或 `configs/pitaya.yaml`） |

## 环境变量

| 变量 | 说明 |
|------|------|
| `PITAYA_ETCD_ENDPOINTS` / `PITAYA_NATS_URL` | **集群必填**（etcd 亦用于共享 lobby 群组与 SD） |
| `PITAYA_SERVER_ID` / `PITAYA_SERVER_SERIAL` | 稳定 Pitaya `server.ID`（优先 ID）；未设时 `--node_id` 推导 `{type}-{n}`，否则 UUID |
| `PITAYA_REQUIRE_STABLE_SERVER_ID` | `1` 时缺少稳定 ID 则启动失败（dual-room compose 开启） |
| `AUTH_JWT_SECRET` | JWT 密钥（connector + account 需一致）；集群 / `PITAYA_ENV=production` 禁止默认 `dev-change-me`，且至少 16 字符 |
| `PITAYA_ENV` | `development`（默认）\| `production`；生产拒绝 `ALLOW_DEMO_LOGIN` |
| `DATABASE_DSN` / `DATABASE_DRIVER` | 默认 SQLite 文件 `pitaya.db`；生产可 postgres/mysql DSN |
| `RATE_LIMIT_REGISTER` / `RATE_LIMIT_LOGIN` / `RATE_LIMIT_CHAT` | 窗口内次数，默认 10 / 20 / 60；`0` 关闭该项 |
| `RATE_LIMIT_WINDOW` | 限流窗口，默认 `1m` |
| `RATE_LIMIT_DISABLED` | `1` 时关闭注册/登录/聊天限流 |
| `DRAIN_TIMEOUT` | SIGTERM 排空等待上限，默认 `15s` |
| `LUBAN_DATA_DIR` | Luban 导出 JSON 目录 |
| `CFG_WATCH` | `1` 时监听配置目录 JSON 变更并自动 Reload |
| `ADMIN_TOKEN` | 设置后才暴露 `POST /admin/cfg/reload`、`GET /admin/cfg`、`GET /admin/ops`、`GET /admin/sessions`、`GET /metrics` 与 `/debug/pprof/`；生产缺省不设更安全 |
| `PITAYA_CONFIG` | Pitaya YAML 路径；文件内默认值可被 `PITAYA_ETCD_ENDPOINTS` / `PITAYA_NATS_URL` 与启动参数覆盖 |
| `PITAYA_MODULE_<NAME>` | 覆盖 YAML 模块开关，如 `PITAYA_MODULE_SHOP=0`；未知 `<NAME>` 启动失败 |
| `ALLOW_DEMO_LOGIN` | `1` 时允许无密码 `connector.login` |

启动失败时 bootstrap 会打印多行 `invalid runtime config:` 说明缺哪项；server ID / Groups 误配也会在启动期 `log.Fatal`。

## 客户端路由

单体（两段）：

1. `account.register` / `account.login` → JWT
2. `connector.bind` `{"token":"..."}`（校验 JWT 后复查账户仍存在且启用；禁用、缺失或查库失败则拒绝绑定）
3. 已绑定会话访问业务路由时再次复查账户：未绑定 `401`，账户缺失 `401`，禁用 `403`，查库 / RPC 失败 `503`。账户禁用或缺失时同时踢掉会话并退组；frontend 每 30 秒复查一次在线会话。查库 / RPC 失败不会踢会话
4. `room.join` → `room.message` notify（须会话已成功 `room.join` 并带 `lobby_joined`，且仍在 `lobby` 组内；否则不广播）
5. 实例房：`room.create` / `room.lookup` / `room.enter` / `room.say` / `room.exit` / `room.kick`（按 `roomId` 查目录；`say`/`exit`/`kick` 须会话当前房绑定对准该 `roomId`；`exit`/`kick` 可省略 `roomId`，改用会话当前实例房；可带 `serverId`，但必须与目录 owner 一致）
6. 示例：`mailbox.send`（可选 `recipient` 发给已接受好友，缺省发给自己；可附带 `item_id`/`quantity`）/ `mailbox.list` / `mailbox.markread` / `mailbox.claim`
7. 示例：`friends.request` / `friends.accept` / `friends.list` / `friends.remove`
8. 示例：`inventory.grant`（非 production）/ `inventory.list` / `inventory.consume`
9. 示例：`shop.list` / `shop.buy`（扣 Luban 起始货币并入账背包；无生产发币路由）
10. 示例：`roominvite.invite` / `roominvite.list` / `roominvite.accept`（房主或当前成员邀请已接受好友；须会话当前房绑定对准该 `roomId` 且调用者仍在组内。受邀者凭邀请取 `roomId` 后仍走 `room.enter`）
11. 示例：`party.create` / `party.invite` / `party.accept` / `party.get` / `party.leave` / `party.enter`（一人一队；队长把队伍绑到自己的实例房须会话当前房绑定对准该 `roomId` 且房主仍在组内。队员拿到同一 `roomId`/`serverId` 仍走 `room.enter`）
12. Push：`onMessage` / `onNewUser` / `onMembers` / `onKicked` / `onRoomInvite` / `onPartyInvite` / `onPartyRoom`

集群（CLI 加 `--cluster`，映射为三元组 `serverType.service.method`）：

- `account.account.register` / `account.account.login`
- `connector.bind`（仍在 frontend；JWT 合法后仍复查账户启用状态）
- 已绑定会话的业务路由再次复查账户；禁用、缺失或 `account.account.checkbind` / 查库失败则拒绝。禁用或缺失时 backend 经 `sys.kick` 通知 connector 断开该会话
- `room.room.join` / `room.room.message`
- 实例房：`room.room.create` / `lookup` / `enter` / `say` / `exit` / `kick`（按 `roomId` 查 etcd 目录发往 owner，绑定与权限规则同单体）
- `account.mailbox.*` / `account.friends.*` / `account.inventory.*` / `account.shop.*` / `account.roominvite.*` / `account.party.*`（与 account 同进程）

## BTA 应用模板

助手侧沙盒部署模板在 [`deploy/bta/`](./deploy/bta/)（单体 + 集群：connector×2 / account×1 / room×2）。配置 `app_preset_dir` 指向该目录即可导入，见 [deploy/bta/README.md](./deploy/bta/README.md)。多副本运营见 [docs/multi-replica.md](./docs/multi-replica.md)。

## 仓库

```text
https://github.com/JINLINBI/pitaya-server
```
