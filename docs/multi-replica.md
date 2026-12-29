# 多副本运营心智（connector / room / account）

本文说明本仓集群下「加副本」时什么能扩、什么会坏、怎么验收。玩法模块开关见 README「模块开关」：各副本须使用同一套 `modules:` / `PITAYA_MODULE_*`；关 `room` 时须同时关 `roominvite` 与 `party`，且集群 `--type room` 不能在 `room` 关闭时启动。独立 `--type` 在其模块全关时也不能启动。

## 一句话结论

| 角色 | 默认可水平扩展？ | 关键依赖 |
|------|------------------|--------|
| **connector** | 是（compose 已 ×2） | 客户端 sticky 到同一 frontend；push 经 NATS 用户主题 |
| **room** | 大厅聊天：**可以**（需 etcd Groups，本仓集群默认） | 稳定 `server.ID`；无 Memory Groups |
| **account** | **否**（当前 SQLite 单卷） | 换 Postgres/MySQL 共享库前保持 1 副本 |

## Memory vs etcd Groups

大厅成员存在 Pitaya **Groups**（组名 `lobby`）。

| 模式 | Groups 实现 | 含义 |
|------|-------------|------|
| 单体 `monolith` | **Memory** | 仅本进程；无跨节点共享 |
| 集群 `connector` / `room` / `account` | **etcd**（`PITAYA_ETCD_ENDPOINTS`） | 所有节点看到同一 `lobby` 成员 |

启动路径：`internal/serverwire.NewGroupService` —— 集群且未配 etcd 会**直接失败**（不会静默落到 Memory）。

Pitaya 官方 cluster demo 常用 Memory Groups；**本仓刻意不用**，否则第二台 room 上的 `join` / `message` 看不到另一副本上的成员，跨 connector 广播会丢。

## Sticky session / frontend affinity

- TCP 连接落在哪台 connector，会话就在那台（本机 session）。
- 客户端应对 **同一用户保持连同一 connector**（hostPort `38080` / `38081` 或 LB sticky）。
- Push：`GroupBroadcast` → NATS `pitaya/connector/user/{uid}/push`，由绑定该 uid 的 connector 投递；**不需要** room 知道 frontend ID。
- 默认开启 Pitaya **unique session**：同一 uid 在第二台 connector bind 会踢掉旧会话。

断线退组：集群 room **不能** `session.OnClose`（`ErrOnCloseBackend`）。**connector** 在 `SessionPool.OnSessionClose` 上退出 `lobby`、会话当前实例房和全部待补退实例房。

### 账户复查与禁用会话

- `connector.bind` 和每条业务路由都复查账户仍存在且启用。connector、room 和全部独立 backend（含需库的）经内部 RPC `account.account.checkbind` 询问 account；只有 account 与单体查本进程账户库。
- 账户禁用或缺失时拒绝请求并踢掉会话：frontend 直接断开，backend 经 `sys.kick` 通知所属 connector。断开后由断线钩子退组。
- frontend 每 30 秒复查一遍已绑定会话，空闲会话也会被踢下线。
- 查库或 RPC 失败时业务路由返回 `503 account lookup failed`，会话保留；定期复查遇到这类错误会结束本轮。

## 扩容指南

### connector

- 加副本即可分担接入；客户端分端口或 LB。
- 验收：`make cluster-smoke` / `make verify`（跨 frontend 广播）。

### room

#### 大厅

可加第二副本。成员存在 etcd Groups，`room.join` / `room.message` 打到不同 room 进程时成员与广播仍一致。

- **选副本：** 没有 `roomId` 的请求（`join` / `message` / `create`）由 connector 上的 `SelectRoomServerForRoute` 处理。payload 带 `serverId` 时发往该副本，该副本不在服务发现中则失败；否则取服务发现 map 遍历到的第一个 room 副本。Go map 遍历起点不固定，但不保证均匀分布。
- **`lobby_joined`：** 成功 `room.join` 在会话上记录 `lobby_joined` 并推到 connector。`room.message` 要求该标记且玩家仍在 `lobby` 组内，否则丢弃。
- **重复加入：** 已成功加入且仍在组内的玩家再 `join` 幂等成功，不再广播 `onNewUser`；此时取成员列表失败也不退组。
- **失败回滚：** 新玩家或 leftover 成员入组后，取成员列表或会话推送失败时 `join` 返回错误，尽量退组并清掉标记。退组也失败留下的 leftover 成员不能发言；重试 `join` 成功后按新加入处理并广播 `onNewUser`。

#### 实例房路由与权限

- `room.create` 在选中的 room 进程创建本地权威房间，返回 `roomId` + `serverId`，并写入 etcd 目录 `pitaya/room/loc/{roomId}`（`serverId`、房主 `owner`，必要时带 `revoked` / `pendingExit`）。旧的纯 `serverId` 值仍可查找。
- `enter` / `say` / `exit` / `kick` / `lookup` 按 `roomId` 查目录，connector 上的 `AddStickyRoute` 把请求发往目录当前 owner。`exit` / `kick` 省略 `roomId` 时用 frontend 会话上的当前实例房。可带 `serverId`，但必须与目录 owner 一致。无会话实例房、目录缺失或过期立刻失败，不回退到 payload `serverId`。owner 不在服务发现中时请求失败。
- `say` / `exit` / `kick`、`roominvite.invite` 与 `party.enter` 都要求会话当前房绑定对准该 `roomId`。除 `exit` 外，调用者还须仍在 `inst:{roomId}` 组内；`exit` 遇到仍绑定但已不在组内的会话时只清掉该绑定。`kick` 与 `party.enter` 还要求调用者是房主。失败回滚解绑后的 leftover 成员不能凭 Group 成员关系或目录房主 uid 执行这些操作，也不能借 `exit` 回收空房。
- 集群 account 的邀请与绑队从 connector 转发的会话快照读取绑定、从 etcd Groups 查成员。成员查询出错时请求失败，Group 已删除视为非成员。
- 上限由 `TbGlobalConfig` 配置：每进程 `max_rooms_per_process` 默认 64，每房 `max_instance_members` 默认 8。
- 断线只退组成员、不删空房。显式 `exit` 后空房，或 `create` 发现本进程已满容量时，才回收空房（先删目录键，再删 Group）。成员计数出错不回收。

#### 重复进房与失败回滚

- **幂等重进：** 已绑定且仍在该房组内的玩家在同一会话再次 `enter` 成功，不再广播 `onNewUser`，也不受人数上限影响。这次重进后续失败时只返回错误，保留原绑定。
- leftover 成员重新 `enter` 按新进房处理，检查人数上限；成功后恢复绑定。
- 已在其他实例房时 `create` / `enter` 返回 `409`。会话记录的旧房已不含该玩家或 Group 已删除时，先清掉陈旧绑定。
- `create` 在写目录、入组、会话推送或取成员列表失败时回滚：先解开创建者，再删目录键，删除成功后才丢掉 registry。目录删除失败时本进程继续持有该房。
- 新加入者的 `enter` 在会话推送或取成员列表失败时只回滚该加入者，房间与其他成员保持。
- `exit` / `kick` 退组失败时返回错误并保持原状，可重试。

#### 会话同步与绑定撤销

集群 room 用 `PushToFront` 把大厅和实例房会话状态写回 connector；单体 frontend 会话无需推送。推送失败一律按失败处理：

- `create` / `enter` 绑定推送失败时回滚本次新入组与绑定并返回错误。
- 清理陈旧绑定推送失败时中止本次 `create` / `enter`；清理补退标记推送失败时按失败的 `create` / `enter` 回滚。
- `exit` 解绑推送失败时返回错误，成员已退组，空房暂不回收。重试 `exit` 完成清理；只有真实退组留下的 `pendingExit` 记录才允许重试时回收空房。
- 解绑推送失败时 owner 撤销该 uid 对本房的绑定，并写入目录项 `revoked`。connector 上残留的旧绑定不能用于 `say` / `exit` / `kick` / `roominvite.invite` / `party.enter`。成功重新 `enter` 或之后成功推送解绑会清掉撤销记录。已写入目录的撤销记录在 owner 重启后恢复。
- 集群 account 的 `roominvite.invite` 和 `party.enter` 先查目录，再经内部 RPC `room.bind.check` 询问 owner，撤销记录未能写入目录时也会被拒绝。owner 无法回答时请求失败。

#### leftover 成员清理

- 回滚退组失败时，会话记下每一间待补退的房间：第一间在 `inst_leave_room_id`，其余在 `inst_leave_room_ids`。断线时 connector 退出当前房和全部待补退房间。
- 成功 `create` / `enter` 后逐间核对：清掉当前房和玩家已不在的房间；仍是 leftover 成员或查询出错的房间保留。
- owner 进程每秒后台重试退组，失败时结束本轮并指数退避到最多 30 秒，同一成员的失败日志每分钟最多一条。补退与 `enter` 串行，已成功重新绑定的玩家不会被退组。后台补退不回收空房，也不改会话标记或撤销记录。
- owner 记录的 leftover 成员不计入人数上限，不出现在 `onMembers`，也不接收实例房广播。
- leftover 记录只在 owner 内存中，owner 重启后靠断线补退。

#### 踢人与半完成的 `room.kick`

- `kick` 先把目标移出 Group，再清掉目标会话上指向该房的绑定。单体直接改本进程会话；集群向全部 connector 发内部 RPC `connector.session.clearinstbind`。某个 connector 失败时继续尝试其余 connector，最后合并返回错误。排空中的 connector 仍接受该 RPC。
- 退组后清绑定或取成员列表失败时向房主返回错误，并在 owner 内存记下进度。重试同一 `roomId` / `uid` 会继续未完成的步骤，`onKicked` 只在两步都成功后推送一次。从未在组内的玩家返回 `404 member not in room`。
- 目标在此期间成功重新 `enter` 时旧进度作废：目标仍在组内则下一次 `kick` 返回 `409 member re-entered room` 并保留新绑定，再 `kick` 一次才按新的踢人处理；目标已离开则返回 `404`。
- 每间房最多保留与人数上限相同数量的半完成记录，超出时淘汰最早的一条。半完成进度不持久化，被淘汰或 owner 重启后重试返回 `404`。

#### 实例房与 owner 进程重启

- 集群依赖稳定 `server.ID`。owner 以同一 `serverId` 在租约窗口内拉起后，启动时扫描目录，把属于本进程的房间挂回 registry 并回写目录。缺 `serverId` 的坏键删除，删除失败只记日志。目录扫描或恢复失败时进程退出。
- 重启时 `inst:{roomId}` 通常仍在 etcd Groups 中，恢复时沿用该 Group。会话仍绑在该房且仍在组内的成员可以继续 `say` 与 `exit`；仍绑定且在组内的房主可以继续 `kick`。已断线、会话丢失或失败回滚已解绑的成员需要重新 `enter`。
- 不做会话迁移，也不从 Groups 重建 `uidRoom`。
- 本机未持有但目录仍指向本进程的房间，会在 `enter` / `lookup` / `say` / `exit` / `kick` 时懒恢复。恢复先回写目录再登记 registry；失败记日志，下一次请求或下一拍续租重试，待重试数量不超过本进程房间上限。
- 旧的纯 `serverId` 目录值没有房主 uid，owner 重启后这类房间可以 `enter` / `say`，但 `kick` 返回 `403`，需空房回收后重建。
- owner 宕机且租约未到期时，目录仍指向旧 `serverId`，请求失败直到该副本回来或租约到期。单体内存目录随进程丢失。

#### 实例房目录租约

- owner 给目录键挂 etcd 租约，TTL **`LocatorLeaseTTL` = 2 分钟**。进程持续续租，并约每 40 秒回写本进程仍持有的房间。
- 续租中断后重新申请租约并重挂目录键，续租循环跟随当前租约。失败每分钟最多记一次日志，未挂上的键约每秒重试。
- 续租与回收互斥，已回收的 `roomId` 不会被写回。回收失败后仍持有的空房继续续租。
- 进程退出时不撤销租约，只停止续租。**同一 `serverId` 在 2 分钟内重启**可恢复已知 `roomId`；超时后 etcd 删除目录键，按 `roomId` 的请求立刻返回未找到，带旧 `serverId` 也一样。
- 单体内存目录不过期。升级前未挂租约的旧键，在对应 owner 以新代码启动并恢复后进入租约。

#### 实例房残留清理

- Groups 与服务发现使用同一组 etcd 地址时开启。创建 Group 前写入不挂租约的索引 `pitaya/room/group/{roomId}`，回收房间时一并删除。
- 每个 room 进程约每 40 秒检查至多 32 个索引键和 32 个目录键。
- 目录键已不存在、且 owner 连续 4 分钟不在服务发现中时，在同一 etcd 事务里删除 `inst:{roomId}` Group 和索引键。owner 仍在服务发现中时保留 Group。
- 本 `serverId` 留下、本进程已不持有且没有目录键的 Group 直接清理。
- 未挂租约的旧目录键在 owner 连续 4 分钟离线后连同 Group 删除。
- 本进程不在服务发现中或读取 etcd 失败时不清理，并重新计算离线时长。
- owner 与 etcd 失联超过宽限期后回来时，若索引已被清理，直接丢弃该房，不再写回目录。
- 本版本之前创建、没有索引键的 Group 在目录键过期后仍需人工清理；owner 以本版本恢复该房后会补上索引。步骤与风险见 [instance-room-ops.md](./instance-room-ops.md)。

每副本设不同稳定 ID（见下）。

### account

- 持有 SQLite 卷；第二副本抢同一文件或不共享数据 → **禁止**。账户、邮箱（附件与好友邮件）、好友、背包、商店、好友邀请进房与组队都挂在这个进程。
- 扩展前：`DATABASE_DRIVER` + 共享 DSN（Postgres/MySQL，见 `make up-postgres` / `make up-mysql` 与 [db-load-layer.md](./db-load-layer.md)），再考虑多副本。库表用版本化迁移，不要再靠 AutoMigrate。

## 配置快照落盘修复

集群节点应用远端配置快照时，落盘或清理失败仍切换内存表，并把本机磁盘记为过期。后续同 hash 的 CatchUp（约每 15 秒）或广播会重试落盘。磁盘过期期间，`POST /admin/cfg/reload` 先用已生效快照补写磁盘并返回错误，不发布；补写会覆盖本地改动，修复后需重新修改文件再 reload。`CFG_WATCH` 在此期间直接拒绝。详见 [cfg-hot-reload.md](./cfg-hot-reload.md)。

## 第二台 room 今天会怎样

| 若… | 结果 |
|-----|------|
| 集群 + etcd Groups（本仓默认） | 大厅 join/广播应跨副本工作；用 `make verify-dual-room` 证明 |
| 误用 Memory Groups | 成员分裂，跨副本 / 跨 connector 聊天丢消息 |
| 两副本相同 `PITAYA_SERVER_ID` | etcd SD 互相覆盖，路由紊乱；必须唯一 |
| 依赖 backend `OnClose` 退组 | 不会执行；须靠 connector 钩子（已接好） |

## `PITAYA_SERVER_ID` / `PITAYA_SERVER_SERIAL` / `--node_id`

Pitaya 默认 `server.ID` 为 UUID。多副本运维建议稳定 ID：

| 来源 | 优先级 |
|------|--------|
| `PITAYA_SERVER_ID` | 最高 |
| `PITAYA_SERVER_SERIAL` | 次之（与 Pomelo serial 心智对齐的别名） |
| `--node_id N`（N>0） | 推导 `{type}-{N}`，如 `room-10` |
| 都无 | 保留 UUID |

`PITAYA_REQUIRE_STABLE_SERVER_ID=1` 时三者皆空 → **启动失败**（dual-room compose 已开启）。

日志含 `server_id=...`；metadata 带 `node_id`。

## BTA 一键部署

权威集群模板 `deploy/bta/pitaya-server-cluster.json` 默认即为 **connector×2 + account×1 + room×2**（`node_id` 10/11），并注入 `PITAYA_REQUIRE_STABLE_SERVER_ID=1`。BTA 用 workload 的 `server_type` / `node_id` 生成 `--type` / `--node_id`，得到稳定 `server.ID`。说明与 sandbox 验收步骤见 [deploy/bta/README.md](../deploy/bta/README.md)。

本地 compose 默认仍是 room×1；双 room 用 `docker-compose.dual-room.yml` / `make verify-dual-room` 证明，不替代 BTA 模板。

## 怎么验收

```bash
# 默认：connector×2 + account×1 + room×1，跨 frontend 广播
make verify

# 双 room：叠加 docker-compose.dual-room.yml（room-10 + room-11，健康口 18085）
make verify-dual-room

# 实例房：双 room + 跨 frontend enter/say/kick（含同会话重复 enter）
# 也可只带 roomId（服务端 lookup）；带 serverId 时须与目录 owner 一致
make verify-instance-room

# 仅烟雾（假定已 up）
make cluster-smoke
make dual-room-smoke   # 会 up dual-room 并跑跨 frontend 烟雾；CLUSTER_SMOKE_UP=0 复用已启动集群
INSTANCE_SMOKE_UP=0 make instance-room-smoke  # 假定 dual-room 已 up
```

CLI 辅助：

```bash
# 等待 push（烟雾用）
go run ./cmd/client --addr 127.0.0.1:38081 --user bob --password secret --register --cluster \
  --expect-push TOKEN --timeout 30

# 发一条后退出
go run ./cmd/client --addr 127.0.0.1:38080 --user alice --password secret --register --cluster \
  --send "hello TOKEN"

# 实例房：创建（打印 room_id=/server_id=）
go run ./cmd/client --addr 127.0.0.1:38080 --user alice --password secret --register --cluster \
  --create-room

# 实例房：带与目录一致的 serverId 进入并发言
go run ./cmd/client --addr 127.0.0.1:38081 --user bob --password secret --register --cluster \
  --enter-room ROOM_ID --room-server SERVER_ID --say "hi"

# 实例房：只带 roomId（服务端按目录查找 owner）
go run ./cmd/client --addr 127.0.0.1:38081 --user bob --password secret --register --cluster \
  --enter-room ROOM_ID --say "hi"

# 房主踢人（须先进入该房）
go run ./cmd/client --addr 127.0.0.1:38080 --user alice --password secret --cluster \
  --enter-room ROOM_ID --kick BOB_UID
```

健康口：connector `18081`/`18082`，account `18083`，room `18084`，dual-room 第二 room `18085`。
