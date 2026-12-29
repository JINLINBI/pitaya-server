# 新增业务服务（复制此模式）

本仓库分层约定：**domain 无 Pitaya 依赖** → **services 薄适配** → **bootstrap 装配 Deps** → **cmd/server 按 `--type` 注册**。

邮箱（`mailbox`）是可运行的金样；好友（`friends`）是第二个可运行样例（申请/接受/列表/解除，持久化关系图，非大厅 sticky）；背包（`inventory`）是读多行表 `TbItem.max_stack` 的配置消费样例。商店（`shop`）读 `TbShop` 目录购买，扣起始货币并入账背包（同一事务）。邮件附件是跨域样例：`mailbox.NewService` 注入背包，`send` 扣发与插信同一事务，`claim` 入账收件人背包。`mailbox.send` 还可带可选 `recipient`：缺省发给自己，发给他人须为已接受好友。好友邀请进房（`roominvite`）挂在 `account`：校验已接受好友，房间是否存在与房主/成员由 Room/Groups/目录判断，邀请还须调用者会话当前房绑定对准该 `roomId` 且调用者仍在组内；受邀者 `accept` 后仍走原来的 `room.enter`。组队（`party`）同样挂在 `account`：一人一队，队长把队伍绑到自己的实例房，队员拿到 `roomId`/`serverId` 后仍走 `room.enter`。新服务优先用脚手架生成骨架并自动挂载，再填业务。

## 0. 脚手架（推荐）

```bash
make new-service NAME=quest
# 等价: ./scripts/new-service.sh quest
```

**默认**把需库业务挂在 `account` 同进程，集群短路由前缀为 `account.<name>.*`。只有显式指定独立 backend 时才会登记新的 `--type`。

生成并**默认自动挂载**：

| 路径 | 内容 |
|------|------|
| `internal/domain/<name>/` | `model.go` / `repository.go` / `service.go` / `service_test.go`（`NewService(repo, cfg)`，与 friends/inventory 一致） |
| `internal/services/<name>/` | `deps.go` + `<name>.go` + `<name>_handler_test.go`（已接 `sessionx.RequireUID` 与 `sessionx.AuthReject`；handler 测用 `handlertest.UseMemoryAccounts` 走真实账户复查） |
| `internal/store/store.go` | `Models` + `Store` 字段 + `fromDB` `NewRepository`（`scaffold:*` 标记块） |
| `internal/bootstrap/bootstrap.go` | `Platform` 字段 + `NewService(..., cfg.Get)` |
| `cmd/server/main.go` | `registerX` + monolith；默认再挂 `account` |
| `cmd/client/main.go` | 默认集群 `accountColocated` 前缀（短路由 → `account.<name>.*`） |
| `internal/modules/extra.go` | 登记可开关模块名；缺省开启 |

常用标志：

```bash
./scripts/new-service.sh quest --dry-run    # 打印挂载 diff，不写挂载文件（仍生成骨架）
./scripts/new-service.sh quest --no-wire    # 只生成骨架
./scripts/new-service.sh quest --wire-only  # 骨架已有时只挂载
./scripts/new-service.sh quest --type quest     # 挂到独立需库 backend --type quest
make new-service NAME=quest TYPE=quest
make new-service NAME=arena KIND=group     # room 风格 Group / sticky，不连库
./scripts/new-service.sh quest --luban     # 额外生成一张 Luban 表
make new-service NAME=quest LUBAN=1
```

挂载逻辑在 `scripts/lib/wire_service.py`，只改 `// scaffold:...:begin/end` 标记块，可重复执行（幂等，gofmt 对齐后也不会重复追加）。挂载文件以 `<包名>svc` 别名 import 新服务，避免被挂载点的局部变量遮蔽。生成骨架前会先校验挂载冲突，被拒绝的名字不留下文件。自测：`./scripts/new-service_test.sh`。

> 优先用单词名（`quest`）。蛇形名（`quest_log`）会生成包名 `questlog`，能编译但不符合常见 Go 目录=包名习惯。  
> 勿用已有服务 / `--type` / 挂载文件已占用标识（如 `mail`、`acct`、`config`、`db`、`frontend`）；脚本与 `wire_service.py` 会拒绝冲突名。

### 独立 `--type`（需库 backend）

未知 `--type` 启动即失败。内置角色仍是 `connector` / `room` / `account` / `monolith`。

要把持久化服务拆出 `account`，显式传入 `--type`（可与服务名相同，也可多个服务共用一个新 type）：

```bash
# 登记 --type quest，进程需库；/readyz 会 ping DB
./scripts/new-service.sh quest --type quest
# 第二个服务挂到同一独立 backend
./scripts/new-service.sh guild --type quest
```

脚手架会额外改：

| 路径 | 内容 |
|------|------|
| `internal/servertypes/types.go` | `scaffold:backend-types` 追加 `{Name, NeedDB: true}` |
| `cmd/server/main.go` | `scaffold:typed-handlers` 按 `svType` 注册；`scaffold:monolith-extra-handlers` 让单体仍挂该服务 |
| `cmd/client/main.go` | `scaffold:independent-services`：短路由 `<name>.*` → `<type>.<name>.*` |

集群启动示例（需 etcd / NATS / JWT，与 account 相同）：

```bash
AUTH_JWT_SECRET=compose-dev-secret \
PITAYA_ETCD_ENDPOINTS=127.0.0.1:2379 \
PITAYA_NATS_URL=nats://127.0.0.1:4222 \
DATABASE_DSN=quest.db \
go run ./cmd/server --type quest --node_id 20 --health_port 18086
```

- `env.NeedDB("quest")` 为 true，bootstrap 开库并装配领域服务。
- `/readyz` 在集群 etcd/NATS 之外还会 ping DB。
- 单体仍注册该服务，客户端两段路由 `<name>.ping` 不变。
- 集群 CLI `--cluster` 发 `quest.quest.ping`（type 与服务名相同时）。
- `--type account` 或不写 `--type`：行为与原来一致，不登记新 type。
- 不能把业务挂到 `room` / `connector` / `monolith` / `standalone` / `frontend`。
- 无库的 Group/sticky 服务用 `--kind group`（见下一节），不要用默认 db 脚手架。
- 独立 backend 经 `account.account.checkbind` 向 account 复查账户，因此可以使用自己的库，业务路由需要 account 在线。与 account 同机跑 SQLite 时请换 `DATABASE_DSN`（或改用共享 Postgres/MySQL），避免抢同一文件。集群滚动时 account 须先于调用 `checkbind` 的进程就绪，顺序见 [rolling-release.md](./rolling-release.md#内部-rpc-依赖)。
- `--wire-only` 续挂独立服务时必须再次带上同一个 `--type`。共用已登记 `--type` 时沿用该 type 原有的 `NeedDB`，不要把 db 与 group 服务混在同一 type。

登记后 `cmd/server --type quest` 可启动；BTA / compose 模板本切片不改，需要时自行加 workload。

### room 风格 Group / sticky（`--kind group`）

默认 `make new-service` **仍然**把需库业务挂在 `account`。独立需库 `--type` 也不变。只有显式 `--kind group` 才生成对照 `room` 的无库模板：

```bash
./scripts/new-service.sh arena --kind group
make new-service NAME=arena KIND=group
# 可另指定 --type；省略时 --type 等于服务名
```

生成：

| 路径 | 内容 |
|------|------|
| `internal/services/<name>/` | `deps.go`、handler（`Join`/`Leave` + Group）、`route.go`（payload `serverId` sticky）、`leave.go`（frontend 退组钩子）、`<name>_handler_test.go` |
| 不生成 | `internal/domain/<name>`、store / bootstrap 库挂载 |

挂载：

- `internal/servertypes/types.go`：`{Name, NeedDB: false}`，`/readyz` **不** ping DB
- `cmd/server`：独立 `--type` + monolith；connector / 单体挂 `AttachFrontendLeaveHook`；connector 挂 `AddStickyRoute`
- `internal/modules/extra.go`：登记模块开关
- `cmd/client`：`independent-services` 前缀

集群需 etcd Groups（与 room 相同）。实例房那种「create 返回 roomId+serverId、权威在 owner 内存」仍以现有 `room` 为金样；脚手架只给可复制的 Join/Leave/sticky 骨架。`Join` 返回本进程 `serverId`，后续 sticky 请求体带上它；不带 `serverId` 时取服务发现 map 遍历到的第一个副本。与其他独立 backend 一样，经 `account.account.checkbind` 复查账户；滚动顺序见 [rolling-release.md](./rolling-release.md#滚动顺序建议)。

```bash
AUTH_JWT_SECRET=compose-dev-secret \
PITAYA_ETCD_ENDPOINTS=127.0.0.1:2379 \
PITAYA_NATS_URL=nats://127.0.0.1:4222 \
go run ./cmd/server --type arena --node_id 30 --health_port 18087
```

BTA / compose 本切片不加该 workload。`--wire-only` 续挂时须再次带 `--kind group`，自定义 `--type` 也要带上；`--no-wire` 打印的续挂命令已包含这两项。

`Join` / `Leave` 沿用 `room` 的成员与会话处理：

- 已在组内时 `Join` 幂等成功（`ErrMemberAlreadyExists` 视为已在组内）。
- 新加入者或会话尚无 `SessionGroupID` 的成员，`Join` 写入该标记后 `PushToFront`；推送失败会退组、清掉标记并返回错误。已在组内且标记一致时不再推送。
- `Leave` 退组失败时保留标记并返回错误；`ErrMemberNotFound` / `ErrGroupNotFound` 视为已离开。清除标记后同样 `PushToFront`，推送失败返回错误，可重试 `Leave`。
- 断线时单体 `OnClose` 与 connector 的 `AttachFrontendLeaveHook` 都会退出默认 group；`AttachFrontendLeaveHook` 还会退出会话另记的其他 group。

### 可选 Luban 表（`--luban`）

默认脚手架不改 `gen/cfg` 与 `data/cfg`。需要为新服务配一张表时加 `--luban`（或 `make new-service NAME=quest LUBAN=1`），db 与 group 模板都支持：

| 路径 | 内容 |
|------|------|
| `gen/cfg/Tb<Name>.go` | `<Name>Config`、`<Name>Table`、`Validate` 与加载函数（对照 `TbItem`） |
| `gen/cfg/tb<name>_test.go` | 加载与缺表测试 |
| `data/cfg/tb<name>.json` | 示例数据 |
| `gen/cfg/Tables.go` / `load.go` / `validate.go` | 接入 `Tables.Tb<Name>`、加载流程与 `summary` 的 `<name>_count` |

db 模板在 `internal/domain/<name>/table.go` 生成 `s.table()`；group 模板给 `Deps` 加 `Cfg`、生成 `h.table()`，并在挂载时注入 `platform.Cfg.Get`。该表在生成骨架时就接入 `gen/cfg`，`--no-wire` 与 `--dry-run` 也会写入，之后 `--wire-only` 不能再带 `--luban`。与已有表重名时拒绝生成。

模块开启时缺表会拒绝加载，关闭该模块时允许缺失。若集群 etcd 中已有 `pitaya/cfg/snapshot`，该快照也必须包含新表文件，否则开启该模块的进程启动失败。升级前可在旧版本进程的 `LUBAN_DATA_DIR` 放入新文件并 `POST /admin/cfg/reload`，把新文件写进快照。扩字段后同步修改 JSON、`Validate` 与读取代码。

## 模块开关

样例与脚手架服务都走同一套启动开关（静态构建，无热插拔）。缺省全部开启。关闭后不注册该模块的路由、Push 与后台任务；调用其路由表现为未知路由。库表迁移仍执行，不删表。

配置写在 `configs/pitaya.yaml` 的 `modules:` 段，或环境变量 `PITAYA_MODULE_<NAME>`（如 `PITAYA_MODULE_QUEST=0`）。开关表、典型组合与 Luban 表规则见 [docs/config.md](./config.md)。未知名字、非法布尔值、或依赖不一致时启动失败。`account` 与 `connector` 不可关闭。某 `--type` 若没有任何该角色应当服务的已开启模块，启动失败（集群 `--type room` 在 `room` 关闭时失败；独立 `--type` 在其模块全关时失败）。`account` / `connector` / `monolith` 仍保留始终开启的平台能力，样例全关也可启动。不会自动打开已关闭的模块。

内置依赖：

- `shop` 需要 `inventory`
- `roominvite` 需要 `room` 和 `friends`
- `party` 需要 `room`
- `mailbox` 无启动依赖。`inventory` 关闭时仍可无附件邮件；附件 send / claim 失败。`friends` 关闭时仍可发给自己，发给他人拒绝。集群 `--type room` 要求 `room` 开启。独立 `--type` 要求至少有一个挂在该 type 上的模块开启

`make new-service` 会：

1. 把服务名与 Host（集群 `--type`，默认 `account`）写入 `internal/modules/extra.go`（缺省开启）
2. db 模板在 bootstrap 里用 `p.ModuleOn("<name>")` 包住 `NewService`
3. 在 `register<Name>` 开头若模块关闭则直接返回（group 模板还会按开关挂 leave hook / sticky）

若新服务依赖其他模块，在 `extra.go` 对应项补 `Requires: []string{"friends"}` 等。调用方开启而依赖关闭时启动失败，**不要**在代码里自动打开依赖。手工加服务时按同样三处改；漏登记名字时，YAML/环境变量写该名字会因未知模块启动失败。

运维关闭商店 / 邮件 / 房间样例：

```yaml
modules:
  shop: false
  mailbox: false
  room: false
  roominvite: false
  party: false
```

可以关掉 `shop` / `inventory` / `friends` 仍保留 `mailbox`。关 `inventory` 时必须同时关 `shop`。关 `friends` 时必须同时关 `roominvite`。关 `room` 时必须同时关 `roominvite` 与 `party`；集群 `--type room` 不能在 `room` 关闭时启动。独立 `--type` 不能在其模块全部关闭时启动。`account` / `connector` / 单体在样例全关时仍可启动。关 `shop` 不必关 `inventory`。

## 1. Domain（`internal/domain/<name>/`）

```text
model.go       # 实体 / GORM 标签
repository.go  # 持久化
service.go     # 用例；只依赖 stdlib + cfg 注入，禁止 import pitaya
service_test.go
```

- 错误用包级 `var ErrXxx = errors.New(...)`
- 不读 `os.Getenv`；配置经构造注入：`NewService(repo, cfg func() *gencfg.Tables)`（脚手架已写入；对照 `friends` / `inventory`）。跨域样例 `mailbox.NewService(repo, cfg, inv, friends)` 额外注入背包与好友，供附件扣发/领取，以及发给已接受好友。
- 限额类规则读 `TbGlobalConfig` 快照（`s.global()`）；多行目录读 `TbItem`（对照 `inventory`）或 `TbShop`（对照 `shop`），便于 `POST /admin/cfg/reload` 后立即生效（见 [cfg-hot-reload.md](./cfg-hot-reload.md)）

## 2. Service handler（`internal/services/<name>/`）

```text
deps.go                 # type Deps struct { ... }  — 不依赖 bootstrap
<name>.go               # Pitaya component；sessionx 取 UID，调用 domain
<name>_handler_test.go  # handler 集成测模板（不启完整 Pitaya）
```

Handler 集成测模板在 `internal/services/handlertest`：`Bound(uid)` / `Unbound()` 构造会话 ctx。先用 `UseAccounts(t, st.Accounts, uids...)` 或 `UseMemoryAccounts(t, uids...)` 写入十进制 player_id，绑定会话就会经过真实账户复查；未安装账户门时 `Bound` 会放行任意 UID。禁用账户用 `UseDisabledAccounts(t, uids...)` 配合 `DisabledCheck` 断言 `403`。金样：`internal/services/mailbox/mailbox_handler_test.go`（未登录 401、绑定后 send/list、另一玩家看不到邮件）。`friends` / `inventory` / `shop` / `roominvite` / `party` 与大厅 `room.join` / `room.message` 同样有绑定/未绑定覆盖；`room.message` 另须已 `room.join`。脚手架会生成 `<name>_handler_test.go`，实现业务后把断言换成真实路由。

```go
type Deps struct {
    Mailbox *domain.Service
}

func New(d Deps) *Handler { ... }
// 需要 Group / RPC 时再注入 pitaya.Pitaya（见 room.New）
```

### 会话鉴权（`internal/sessionx`）

需登录的路由统一：

```go
uid, err := sessionx.RequireUID(ctx)
if err != nil {
    code, msg := sessionx.AuthReject(err)
    return &Resp{Code: code, Msg: msg}, nil
}
```

`sessionx.AuthReject` 返回 `Code` 与 `Msg`（映射如下）。脚手架生成的 handler 与金样服务都应返回 `AuthReject` 的结果，不要硬编码文案或把所有拒绝都写成 `401`。

| 错误 | `Code` / `Msg` |
|------|----------------|
| `sessionx.ErrNotBound` | `401` / `not logged in` |
| 账户缺失 | `401` / `account not found` |
| 账户禁用 | `403` / `account disabled` |
| 查库 / `account.account.checkbind` 失败或未安装账户门 | `503` / `account lookup failed` |

账户禁用或缺失时 `RequireUID` / `RequireSession` 还会踢掉会话。

需要 session 对象（Push / OnClose / Get）时用 `sessionx.RequireSession(ctx)`。  
`room`、`mailbox`、`friends`、`inventory`、`shop`、`roominvite` 与 `party` 已按此模式接入；不要再手写 `GetSessionFromCtx` + 空 UID 判断。

## 3. Store + Bootstrap（通常已由脚手架挂载）

DB 边界见 [db-load-layer.md](./db-load-layer.md)。启动走版本化迁移，**新表必须补** `internal/store/migrate/sql/{sqlite,postgres,mysql}` 的 up/down SQL；脚手架目前只改 Models / 挂载，不生成迁移文件。

脚手架会改以下标记块；手工改时也只在块内追加：

1. `internal/store/store.go`：`scaffold:domain-imports` / `repo-fields` / `models` / `repos`
2. `internal/bootstrap/bootstrap.go`：`scaffold:domain-imports` / `services` / `new-service`（`NewService(..., cfg.Get)`）

## 4. 注册与客户端路由（通常已由脚手架挂载）

| 模式 | 怎么挂 |
|------|--------|
| `monolith` / `standalone` | `app.Register`；客户端两段路由 `service.method` |
| 集群 backend（需 DB，默认 account） | 只 `Register` handler；默认与 account 同进程 |
| 集群独立 `--type`（`--type quest`） | 只在该 backend 与 monolith 注册；`NeedDB` 含该 type |
| 仅前端（connector） | 一般不挂业务；客户端用三元组 `serverType.service.method` 经 connector 转发 |

集群路由示例：进程 `--type account` 上的 `mailbox.send` → 客户端发 `account.mailbox.send`（CLI：`--cluster`）。  
默认 CLI 前缀来自 `cmd/client` 的 `accountColocated`（`scaffold:account-services`）；独立 type 来自 `independentServices`（`scaffold:independent-services`）。新服务名由脚手架追加，无需再改 map。

`cmd/server` 标记块：`scaffold:service-imports` / `deps` / `account-handlers`（monolith 与 account 各一处）/ `monolith-extra-handlers` / `typed-handlers` / `register-funcs`；group 模板另用 `frontend-leave`（monolith 与 connector 各一处）/ `frontend-sticky`。模块登记在 `internal/modules/extra.go` 的 `scaffold:modules`。

路由名 = 组件名 + 方法名小写，如 `mailbox.send` / `mailbox.claim` / `friends.request` / `shop.buy` / `roominvite.invite` / `party.create`；db 占位骨架为 `<name>.ping`，group 骨架为 `<name>.join` / `<name>.leave`。

## 5. 清单

- [ ] `make new-service NAME=...`（默认已挂载到 account；独立进程加 `TYPE=...`；或 `--no-wire` 后手工改标记块）
- [ ] domain 单元测试（不启 Pitaya）
- [ ] handler 集成测（`internal/services/<name>/*_handler_test.go`，用 `handlertest`）
- [ ] 新表已写入三套 driver 的版本化迁移（勿只靠 AutoMigrate；`--kind group` 无表）
- [ ] handler 使用 `sessionx.RequireUID` / `RequireSession`，错误经 `sessionx.AuthReject` 映射
- [ ] 模块已登记到 `internal/modules/extra.go`；有依赖则写 `Requires`（脚手架默认已登记、无依赖）
- [ ] 限额读 `cfg` / `TbGlobalConfig`（需要时）；独立配置表用 `--luban`
- [ ] `go test ./...`
- [ ] 单体：`AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250`
- [ ] 集群：需库业务挂在 account 或独立 `--type`；独立 backend 需要 account 在线以复查账户；`make verify` 仍覆盖默认集群

## 反模式

- 在 `cmd/server` 写业务逻辑
- domain 引用 `pitaya` / `component`
- services 直接 import `bootstrap`（用 `Deps` 注入）
- 各 handler 各自复制「取 session / 判 UID」逻辑（用 `sessionx`）
- 删掉或绕开 `scaffold:*` 标记后又手改多处（下次脚手架无法幂等挂载）
- 未写 `--type` 却手工把服务只挂到新进程，导致 `NeedDB` / CLI 前缀 / monolith 漏挂
