# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## 项目概述

个人 **Pitaya 游戏服务器框架**起步仓库。当前阶段提供：

- GORM 账户（注册/登录 JWT）+ connector 绑会话 + 大厅聊天 + 邮箱（附件 / 好友邮件）/ 好友 / 背包 / 商店 / 好友邀请进房 / 组队样例；库表走版本化迁移（默认仍 SQLite）。样例模块可用 `configs/pitaya.yaml` 的 `modules:` 或 `PITAYA_MODULE_*` 关闭，缺省全开
- Luban 服务端配置（`gen/cfg` + `data/cfg`）与 HTTP 热重载
- TCP connector（可多实例）+ room 后端
- CLI 客户端，可指定不同 `--addr` 验证多容器 hostPort 暴露
- 与 **backend-tool-assistant（BTA）** 对接的轻量镜像 / 启动参数约定

模块路径：`github.com/JINLINBI/pitaya-server`（Go module，不是可安装库；从仓库根直接 `go run`）。

本仓库目标是演进成个人服务器框架；**先把聊天骨架与部署契约做稳**，再加玩法系统。

## 常用命令

```bash
# 默认验收（集群 up + 健康等待 + 跨 frontend 广播烟雾）
make verify
# 双 room 验收（compose 叠加 + 第二 room 健康口 18085）
make verify-dual-room
# 实例房验收（双 room + 跨 frontend enter/重进/say/kick）
make verify-instance-room

# 单体（同进程 connector + account + mailbox + friends + inventory + shop + roominvite + party + room）
AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250
go run ./cmd/client --addr 127.0.0.1:3250 --user alice --password secret --register

# 集群运维（CLI 需 --cluster）
make up / make down / make rebuild / make logs / make cluster-smoke
go run ./cmd/client --addr 127.0.0.1:38080 --user alice --password secret --register --cluster

# 构建与单测
make build && make test
```

健康检查：单体 `GET http://127.0.0.1:8008/healthz`（存活；BTA 仍用此路径）；就绪 `GET /readyz`（集群 etcd/NATS，NeedDB 时 DB ping）。compose 下 connector `18081/18082`、account `18083`、room `18084`。详见 [docs/observability.md](./docs/observability.md)。

新增业务：复制 [docs/adding-a-service.md](./docs/adding-a-service.md)（对照 `mailbox`）。

## 架构

```
cmd/server                    monolith | connector | account | room | 脚手架 --type
internal/bootstrap            装配 store / JWT / cfg.Manager / domain services
internal/platform             db（仅连接）, auth, cfg 热更, env（集群校验 JWT/etcd/nats）, ratelimit, drain, sqlitebak
internal/store                Models + 版本化迁移 + Repository 构造
internal/domain/account       账户用例（无 Pitaya 依赖）
internal/domain/mailbox       邮箱示例领域（无 Pitaya 依赖）
internal/domain/friends       好友示例领域（申请/接受，无 Pitaya 依赖）
internal/domain/inventory     背包示例领域（读 TbItem.max_stack，无 Pitaya 依赖）
internal/domain/shop          商店示例领域（读 TbShop + 起始货币，购买入背包）
internal/domain/roominvite    实例房好友邀请领域（已接受好友；无 Pitaya 依赖）
internal/domain/party         组队示例领域（一人一队；无 Pitaya 依赖）
internal/services/account     account.register / account.login；集群内部 RPC account.account.checkbind 供 bind 与业务路由复查
internal/services/mailbox     mailbox.send / list / markread / claim（send 可选 recipient 发给已接受好友，缺省自己；可附带背包道具）
internal/services/friends     friends.request / accept / list / remove
internal/services/inventory   inventory.grant（非 production）/ list / consume
internal/services/shop        shop.list / shop.buy（扣货币并入账背包；无生产发币路由）
internal/services/roominvite  roominvite.invite / list / accept（房主或当前成员邀请好友；受邀者凭邀请取 roomId）
internal/services/party       party.create / invite / accept / get / leave / enter（队长绑实例房；队员仍 room.enter）
internal/services/connector   connector.bind（JWT，并复查账户仍启用）；ALLOW_DEMO_LOGIN 时 connector.login；内部 RPC connector.session.clearinstbind
internal/sessionx             业务路由须已 Bind，并复查账户仍启用（禁用 / 缺失 / 查库或 RPC 失败则拒绝）；禁用或缺失时踢掉会话，frontend 定期复查空闲会话
internal/services/room        大厅聊天与实例房；内部 RPC room.bind.check
internal/health               /healthz 存活、/readyz 就绪；ADMIN_TOKEN 时 /metrics、cfg 读写、session dump 与 pprof
internal/obs                  请求 JSON 日志与 bind/join/RPC error 计数
gen/cfg + data/cfg            Luban 生成物与 JSON 数据（全局限额 + 道具目录 + 商店目录）
configs/pitaya.yaml           Pitaya 运行时默认 + 玩法模块开关（环境变量与 flags 可覆盖）
internal/modules              模块目录、依赖校验、YAML/环境变量加载
docs/adding-a-service.md      新服务注册约定
docs/db-load-layer.md         DB 打开 / 版本化迁移 / 仓储边界 / Postgres·MySQL overlay
docs/sqlite-backup.md         SQLite 备份与恢复
docs/drain-and-limits.md      SIGTERM 排空与敏感路由限流
docs/cfg-hot-reload.md        Luban 热更、校验、集群 NATS 广播快照
docs/observability.md         /healthz vs /readyz、请求日志、薄计数、pprof
docs/rolling-release.md       滚动发布清单（内部 RPC 依赖 + 限流 + SIGTERM 排空；不改 compose/BTA 探针）
```

### 运行模式

| `--type` | 说明 |
|----------|------|
| `monolith` / `standalone` | `pitaya.Standalone`；同进程 connector + account + mailbox + friends + inventory + shop + roominvite + party + room；无需 etcd/nats |
| `connector` | 集群 frontend；TCP acceptor；需 etcd + nats |
| `room` | 集群 backend；大厅 handler；需 etcd + nats |
| `account` | 集群 backend；账户/邮箱/好友/背包/商店/房间邀请/组队与 DB；Register handler 并提供 checkbind 内部 RPC；需 etcd + nats |
| 脚手架 `--type` | 独立集群 backend；`make new-service NAME=... TYPE=...` 登记；需库时 `NeedDB` 与 `/readyz` DB ping 包含该 type；默认仍把新持久化服务挂在 `account`；`LUBAN=1` 额外生成 Luban 表 |

环境变量（集群）：

- `PITAYA_ETCD_ENDPOINTS`（逗号分隔，如 `etcd:2379`；集群下同时用于 **Groups** 与 SD）
- `PITAYA_NATS_URL`（如 `nats://nats:4222`）
- `PITAYA_SERVER_ID` / `PITAYA_SERVER_SERIAL` / `--node_id`（稳定 `server.ID`；`PITAYA_REQUIRE_STABLE_SERVER_ID=1` 时缺一不可）

CLI / 容器参数（对齐 BTA workload）：

- `--type`、`--port`（仅 frontend）、`--node_id`、`--health_port`

默认 connector 容器内端口 **3250**；compose / BTA 集群模板把两个 connector 分别映到宿主机 **38080 / 38081**。

环境变量（平台）：

- `DATABASE_DSN` / `DATABASE_DRIVER`（默认 SQLite `pitaya.db`；Postgres/MySQL 见 db-load-layer）
- `RATE_LIMIT_*` / `DRAIN_TIMEOUT`（注册登录聊天限流与 SIGTERM 排空）
- `AUTH_JWT_SECRET`（集群 / production 禁止默认 `dev-change-me`，≥16 字符）
- `PITAYA_ENV`（`development`\|`production`；生产拒绝 demo 登录）
- `LUBAN_DATA_DIR`（默认 `data/cfg`）
- `CFG_WATCH`（`1` 时 fsnotify 自动 Reload）
- `ADMIN_TOKEN`（配置后启用热更 API、`GET /admin/cfg`、`GET /metrics`、session dump 与 pprof；reload 响应带 hash 与 summary）
- `PITAYA_CONFIG` / `--config`（Pitaya YAML；缺省 `configs/pitaya.yaml`）
- `PITAYA_MODULE_<NAME>`（覆盖模块开关，如 `PITAYA_MODULE_SHOP=0`；未知名字启动失败）
- `ALLOW_DEMO_LOGIN`（默认关；演示 UID 为 `demo:<username>`，集群各进程都开启时演示会话才跳过账户复查）

配置热更约定见 [docs/cfg-hot-reload.md](./docs/cfg-hot-reload.md)（校验 fail-closed、集群 etcd 持久化 + NATS 广播同一份快照）。远端快照落盘失败时内存仍切换，后台重试落盘；磁盘过期期间 admin reload 先补写并返回错误，不发布。`shop` 开启时缺少 `tbshop.json` 会拒绝加载。

集群启动时 `env.Validate` 会校验 etcd / nats / JWT，失败信息为多行列表。

### 客户端路由

单体两段：`account.register` → `connector.bind` → `room.join` / `room.message` / `mailbox.*` / `friends.*` / `inventory.*` / `shop.*` / `roominvite.*` / `party.*`。

集群需三元组（CLI `--cluster`）：`account.account.*`、`room.room.*`、`account.mailbox.*`、`account.friends.*`、`account.inventory.*`、`account.shop.*`、`account.roominvite.*`、`account.party.*`；独立 `--type` 为 `<type>.<service>.*`；`connector.bind` 仍两段。

Push：`onMessage` / `onNewUser` / `onMembers` / `onKicked` / `onRoomInvite` / `onPartyInvite` / `onPartyRoom`。`GroupBroadcast` frontend 类型固定 `connector`。

- **账户复查：** `connector.bind` 与业务路由复查账户仍存在且启用，account 以外的集群进程（含独立 backend）经 `account.account.checkbind`。禁用或缺失时踢掉会话并退组，frontend 每 30 秒复查在线会话；查库或 RPC 失败返回 `503` 且不踢会话。
- **大厅：** group `lobby`。成功 `room.join` 写入 `lobby_joined`，`room.message` 要求该标记且仍在组内。无 `roomId`、无 `serverId` 的请求取服务发现 map 遍历到的第一个 room 副本。
- **实例房路由：** group `inst:{roomId}`，路由 `room.create` / `lookup` / `enter` / `say` / `exit` / `kick`。按 `roomId` 查 etcd 目录发往 owner；`exit`/`kick` 省略 `roomId` 时取会话当前实例房。`serverId` 可选且须与目录 owner 一致；目录缺失或过期立刻失败。
- **权限：** `say` / `exit` / `kick` / `roominvite.invite` / `party.enter` 要求会话当前房绑定对准该 `roomId`。`say` / `kick` / 邀请 / 绑队还要求调用者在组内，`kick` 与 `party.enter` 要求房主。leftover 成员不能凭 Group 成员关系或目录房主 uid 操作。
- **重复进房：** 已绑定且在组内的玩家同一会话再 `enter` / `join` 幂等成功；失败时保留原绑定。
- **会话同步：** `PushToFront` 失败按失败处理。解绑推送失败撤销该绑定并写入目录 `revoked`；集群 account 经 `room.bind.check` 向 owner 确认，owner 无法回答时拒绝。
- **leftover 清理：** 回滚退组失败的房间记在 `inst_leave_room_id` 和 `inst_leave_room_ids`，断线全部补退。owner 后台重试退组，期间 leftover 成员不占人数、不收广播。
- **踢人：** 集群经 `connector.session.clearinstbind` 清目标绑定。退组后的步骤失败可重试同一 `kick`，`onKicked` 只推送一次；目标已成功重新进房且仍在组内时返回 `409` 并保留新绑定。
- **邀请与组队：** 房主或当前成员 `roominvite.invite` 邀请已接受好友，受邀者 `roominvite.accept` 后走 `room.enter`。`party.create` / `invite` / `accept` / `get` / `leave` / `enter`，一人一队，队长离开即解散；队员拿到 `roomId`/`serverId` 后走 `room.enter`。
- **重启与租约：** 目录租约 TTL 2 分钟。owner 以同一 `serverId` 在窗口内重启后恢复实例房，仍绑定且在组内的成员可继续 `say` / `exit`，房主可继续 `kick`，其他人需重新 `enter`。超时后目录键删除。owner 连续 4 分钟不在服务发现中后，后台清理它留下的 `inst:{roomId}` Group 和未挂租约的旧目录键。房间权威仍在 owner 进程内存，不做会话迁移。

多副本运营（Memory vs etcd Groups、frontend sticky、实例房按 roomId 查目录、扩容、双 room、`PITAYA_SERVER_ID`）：见 [docs/multi-replica.md](./docs/multi-replica.md)。

## 与 BTA 的契约

**权威模板目录：`deploy/bta/`**（`pitaya-server.json` / `pitaya-server-cluster.json`）。  
助手通过 `app_preset_dir`（或 `ASSISTANT_APP_PRESET_DIR`）指向该路径导入，**不**在 BTA 二进制内嵌 Pitaya。说明见 [deploy/bta/README.md](./deploy/bta/README.md)。

模板约定：

- 用本仓库 Dockerfile 风格的 inline 构建（`go build ./cmd/server` + `data/cfg`）
- 集群 ephemeral：`etcd` + `nats`，注入 `PITAYA_ETCD_ENDPOINTS` / `PITAYA_NATS_URL`
- 集群 workload：`connector`×2 + `account`×1 + `room`×2（`room`/`room-11`）；`container_args` 可由 `server_type` / `node_id` 推导（覆盖镜像 CMD）；`PITAYA_REQUIRE_STABLE_SERVER_ID=1`
- 健康口：`container_port=8008`，`health_path=/healthz`

改启动参数、环境变量名或健康路径时，必须同步改 `deploy/bta/*.json`，否则一键部署会断。

GitLab 项目占位常为 `demo/pitaya-server`；真实流水线需改成可达仓库。

## 代码约定

- 注释、日志、面向用户的 CLI 文案、提交说明用**中文**；提交用 Conventional Commits（如 `feat(room): ...`、`fix(client): ...`）
- 包分层：`cmd` 只装配；`internal/domain/*` 无 Pitaya；`internal/services/*` 薄适配（`Deps`，不直接依赖 `bootstrap`）；`platform/db` 只负责连接，`store` 负责 Models/仓储；集群 Groups 经 `internal/serverwire` 接 etcd
- 依赖 Pitaya v3（`github.com/topfreegames/pitaya/v3`）；传输默认 **TCP**（`pitaya/pkg/client` + `TCPAcceptor`）
- 持久化默认 SQLite（`github.com/glebarez/sqlite` 纯 Go，镜像 CGO_ENABLED=0）；生产用 `DATABASE_DSN` 切 Postgres/MySQL（见 [docs/db-load-layer.md](./docs/db-load-layer.md)）
- 镜像：`CGO_ENABLED=0` 静态编译；`ENTRYPOINT` 为 `/app/pitaya-server`，`CMD` 可被 K8s args 覆盖

## 非目标（当前阶段）

- 完整玩法 / 数值
- WebSocket 网关或 Unity 客户端（可后续加，勿破坏现有 TCP CLI 验收）
- 在本仓库内嵌 BTA 或改 BTA 源码（BTA 在独立仓库）

## 验收清单

本地单体：单进程 login + 聊天通。

本地集群：`make verify`（推荐）；或两个 CLI 分别连 `38080` / `38081`。

BTA：集群模板部署后，同样用 CLI 验双端口。
