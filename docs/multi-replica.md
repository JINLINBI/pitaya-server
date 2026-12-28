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

断线退大厅：集群 room **不能** `session.OnClose`（`ErrOnCloseBackend`）。本仓在 **connector** 的 `SessionPool.OnSessionClose` 上从 etcd `lobby` 退组。

## 扩容指南

### connector

- 加副本即可分担接入；客户端分端口或 LB。
- 验收：`make cluster-smoke` / `make verify`（跨 frontend 广播）。

### room

- **大厅：** 可加第二副本（etcd Groups + 默认 random 路由）。`room.join` / `room.message` 可能打到不同 room 进程；成员与广播仍一致，因为 Groups 在 etcd。成功 `room.join` 会在会话上记录 `lobby_joined` 并推到 connector，`room.message` 要求该标记且玩家仍在 `lobby` 组内。新玩家或 leftover 成员入组后若 `GroupMembers` 或会话推送失败，Join 返回错误，尽量退组并清掉该标记；退组也失败时留下的 leftover 成员不能发言。leftover 成员重试 Join 成功后按新加入处理并广播 `onNewUser`。已成功加入且仍在组内的玩家再 Join 幂等成功，失败时也不退组。滚动升级期间，在旧版 room 上加入的玩家没有该标记，需要重新 `room.join` 才能在新版 room 上发言。
- **实例房（按 roomId 查目录）：** `room.create` 在**某一** room 进程创建本地权威房间，返回 `roomId` + `serverId`，并把 `roomId → {serverId, owner}` 写入 etcd 目录 `pitaya/room/loc/{roomId}`（旧值若仍是纯 `serverId` 字符串，查找仍可用）。后续 `room.enter` / `room.say` / `room.exit` / `room.kick` 按 `roomId` 查目录，connector 上 `AddStickyRoute` 粘到目录当前 owner。客户端可只带 `roomId`；`room.exit` / `room.kick` 也可省略 payload `roomId`，此时用 frontend 会话上的当前实例房再查目录。也可继续带 `serverId`，但必须与目录 owner 一致，不一致则拒绝，不会改写到 payload 指定的副本。无会话实例房、目录缺失或过期立刻失败，不得回退到 sticky `serverId`。也可先调 `room.lookup` `{roomId}` 拿到 `serverId`。若打到错误副本 → `404 room not on this server` / `serverId mismatch`。`room.say` / `room.exit` 要求会话当前房绑定对准该 `roomId` 且调用者仍在 `inst:{roomId}` 成员内。失败的 Create/Enter 解开绑定后，即使退组失败仍留在 Group 里，也不得仅凭已知 `roomId` 继续 `say` 或离开，也不得因 leftover `exit` 回收空房。已在其他实例房时 `enter`/`create` → `409`。房主（创建者）可用 `room.kick` `{roomId, uid}` 把成员移出 Group；`kick` 须会话当前房绑定对准该 `roomId`，且调用者仍是房主并在组内。失败的 Create/Enter 解开绑定后，即使退组失败且目录删除失败仍把创建者留作房主、仍留在 Group 里，也不得仅凭目录/内存房主 uid 或 leftover 成员关系踢人。被踢者不能再 `say`。房主或当前成员可用 `roominvite.invite` 邀请已接受好友；邀请须会话当前房绑定对准该 `roomId` 且调用者（含房主）仍在 `inst:{roomId}` 成员内，集群 account 从 connector 转发的会话快照读取该绑定、从 etcd Groups 查成员，不迁会话。成员查询出错时请求失败，Group 已删除视为非成员。失败的 Create/Enter 解开绑定后，即使退组失败仍留在 Group 里，也不得仅凭 leftover 成员关系或目录房主邀请。邀请记在 account 库，受邀者 `roominvite.accept` 拿到 `roomId`/`serverId` 后再 `room.enter`。组队记在 account 库：队长 `party.enter` 把自己创建的实例房绑到队伍；`party.enter` 须会话当前房绑定对准该 `roomId` 且房主仍在 `inst:{roomId}` 成员内，集群 account 从 connector 转发的会话快照读取该绑定、从 etcd Groups 查成员，不迁会话。成员查询出错时请求失败，Group 已删除视为非成员。失败的 Create 解开绑定后，即使目录删除失败仍把创建者留作房主，也不得仅凭目录房主 uid 把队伍绑到该房。队员凭 `party.get` 或 `onPartyRoom` 拿到同一 `roomId`/`serverId` 后再 `room.enter`。每进程最多 64 个实例房，每房人数上限默认 8。断线只退组成员、**不删空房**（create 后客户端退出仍可供他人 enter）；显式 `exit` 空房、或 Create 在**已满容量**时 prune 才删目录并 `GroupDelete`（计数出错不删）。Create 在 `PutOwned` 报错、入组失败，或入组后 `GroupMembers` 失败时，会先解开创建者会话与 `uidRoom`，再先删目录键（写入可能已发生），成功删除后才丢掉 registry。失败的 Create 响应不得把创建者留在未成功返回的房间上。目录删除失败时本进程继续持有该房，目录键仍指向当前 owner，不得先丢掉 registry。Enter 在新加入者已入组并绑定后若 `GroupMembers` 失败，会解开该加入者会话与 `uidRoom` 并尽量退组；失败的 Enter 响应不得把加入者留在未成功返回的房间上。只回滚该加入者，房间与既有成员保持；退组失败时也不丢掉 registry，目录仍指向本进程持有的房间。成员列表用 etcd Groups 名 `inst:{roomId}` 做广播；断线退组仍走 connector SessionClose 钩子。`room.exit` 在 `GroupRemoveMember` 失败时不得报成功，也不得解开当前房绑定，以便重试或断线仍能按会话 `roomId` 退组。`room.kick` 在 `GroupRemoveMember` 失败时同样不得报成功，也不得清 `uidRoom` 或推 `onKicked`，目标仍留在 `inst:{roomId}` 且可 `say`，房主可重试。Create/Enter 失败回滚须先退组再解绑；退组失败时仍解开当前房绑定，并留下断线补退标记。解开绑定后不得再按 leftover 成员关系 `say`、`exit` 或 `kick`，也不得仅凭目录房主 uid `party.enter`。
- **实例房 leftover 成员清理：** 失败回滚退组失败时，会话会记下每一间待补退的房间：第一间写在 `inst_leave_room_id`，其余写在 `inst_leave_room_ids`。断线时 connector 退出全部这些房间。成功 `create`/`enter` 后逐间核对补退标记，只清掉当前房和玩家已不在的房间。owner 进程在组件启动后每秒后台重试退组，失败时结束本轮并指数退避到最多 30 秒，同一成员的失败日志每分钟最多一条。补退与 `enter` 共用同一把锁；玩家已成功重新绑定该房时不再退组。组件关闭时停止重试。后台补退不回收空房，也不改会话补退标记或撤销记录。owner 记录的 leftover 成员不计入人数上限，不出现在 `onMembers`，也不接收实例房广播；leftover 成员自己重新 `enter` 时仍检查人数上限。leftover 记录只在 owner 内存中，owner 重启后不再识别，此时仍靠断线补退。滚动升级期间，旧版 connector 和旧版 room 只认 `inst_leave_room_id`。
- **半完成的 `room.kick`：** `kick` 已把目标移出 Group 后，若清目标绑定或读取 `GroupMembers` 失败，向房主返回错误，并在 owner 内存记下这次进度。房主重试同一 `roomId`/`uid` 的 `kick` 会继续未完成的步骤；从未在组内的玩家仍返回 `404 member not in room`。`onKicked` 只在两步都成功后推送一次。目标在此期间成功重新 `enter` 该房时，旧进度作废：目标仍在组内则下一次 `kick` 返回 `409 member re-entered room`，保留新的成员关系和会话绑定，之后再 `kick` 才按新的踢人处理；目标已离开则返回 `404`。失败的重新 `enter` 不作废旧进度。集群清绑定通过内部 RPC `connector.session.clearinstbind` 发给全部 connector；某个 connector 失败时仍继续尝试其余 connector，最后合并返回错误。排空中的 connector 仍接受该 RPC。每间房最多保留与人数上限相同数量的半完成记录，超出时淘汰最早的一条，被淘汰的目标重试返回 `404`。半完成进度不持久化，owner 重启后重试返回 `404`。
- **实例房会话同步：** 集群 room backend 用 `PushToFront` 把实例房会话状态写回 connector；单体 frontend 会话返回 `ErrFrontSessionCantPushToFront`，视为成功。`room.create` / `room.enter` 绑定推送失败时回滚本次新入组与绑定并返回错误；调用前已绑在该房的成员重复 `enter` 只返回错误。清理陈旧绑定（`forgetIfLeft`）推送失败时中止本次 `create`/`enter`。清理补退标记推送失败时按失败的 `create`/`enter` 回滚。`room.exit` 解绑推送失败时返回错误，成员已退组，空房暂不回收，重试 `exit` 可完成清理。只有真实退组后留下的撤销记录（目录项 `pendingExit`）才允许重试时回收空房。解绑推送失败时 owner 把该 uid 记入目录项的 `revoked` 列表，connector 上残留的旧绑定不能用于 `say`/`exit`/`kick`/`roominvite.invite`/`party.enter`；成功重新 `enter` 或之后成功推送解绑会清掉该记录。集群 account 的 `roominvite.invite` 和 `party.enter` 还会通过内部 RPC `room.bind.check` 询问 owner，因此撤销记录未能写入目录时也会被拒绝；owner 无法回答时请求失败。
- **实例房与 owner 进程重启：** 房间权威仍在 owner 进程内存 registry。集群依赖**稳定** `server.ID`（`PITAYA_SERVER_ID` / `--node_id`）。owner 以同一 `serverId` 拉起后，启动时扫描 `pitaya/room/loc/`：属于本进程的键重新挂回 registry 并回写目录（rebind），缺 `serverId` 的坏键删除；删除失败记日志，该键不得当作已清理，其它本进程有效房间仍恢复。其它副本的键不动。重启时 `inst:{roomId}` 往往仍在 etcd Groups 里，Pitaya `GroupCreate` 会返回 already exists，rebind 把它当作成功。同一 `roomId` 不再因为 registry 空白而永久 404。目录仍指向本进程时，首次 `enter`/`lookup`/`kick` 也会懒恢复该房。rebind 先回写目录，成功后才登记到 registry；懒恢复失败记日志，该房暂不由本进程持有，下一次请求重新尝试。懒恢复失败的房间会在下一拍续租时重试，待重试数量不超过本进程房间上限。etcd Groups 不随 room 进程消失：会话仍绑在该房且仍留在组内的成员可以继续 `say` 与 `exit`；已断线、会话丢失或失败回滚已解开绑定的成员需要重新 `enter`。**不**做会话迁移，也不把 `uidRoom` 从 Groups 重建。升级前创建的房间，目录值仍是纯 `serverId`，没有房主 uid；这类房间在 owner 重启后可以再 `enter`/`say`，但 `kick` 会因无法恢复房主而 `403`，需要空房回收后重建。Groups 成员列表不能推断创建者，当前也不另开存储。owner 宕机且尚未拉起时，只要目录租约未到期，键仍指向旧 `serverId`，请求会失败，直到该副本回来或空房被回收。单体 Memory 目录随进程一起丢失，重启后旧 `roomId` 仍是 404。启动时目录扫描失败则进程退出，不会带着空 registry 对外服务。
- **实例房目录租约（永久下线清理）：** 集群 room owner 给 `pitaya/room/loc/{roomId}` 挂 etcd 租约，TTL **`LocatorLeaseTTL` = 2 分钟**，约每 40 秒续租并回写本进程仍持有的房间。续租中断后重新申请租约并重挂目录键，续租循环随即改为续当前租约；失败每分钟最多记一次日志，未挂上的键约每秒重试。空房回收与 Create 在 `PutOwned` 报错、入组失败，或入组后 `GroupMembers` 失败后的回滚都会先解开创建者绑定（若已绑上），再先删目录键，成功后才丢掉 registry；目录删除失败则房间仍由本进程持有。续租与回收互斥，已回收的 `roomId` 不会被续租重新写入。仍存在的房间（含回收失败后仍持有的空房）会持续刷新目录键。该 TTL 长于默认排空 `DRAIN_TIMEOUT=15s` 加常规拉起，因此**同一 `serverId` 在 2 分钟内重启**仍能从目录恢复已知 `roomId`。进程退出时**不撤销**租约，只停止续租，窗口从停止续租起算。超过 2 分钟仍未以该 `serverId` 回来，etcd 删除目录键；connector / account 再按 `roomId` 查找会得到未找到，frontend 立刻返回 `room not found`，即使 payload 仍带旧 `serverId` 也不会粘到已下线的 owner。窗口内目录仍有效时，行为与以前相同：owner 未拉起则请求失败。单体 Memory 目录不过期。升级前未挂租约的旧键，要等对应 owner 以新代码启动并 rebind 后才进入租约。
- **实例房残留清理：** 集群 room 在创建 Group 前把 `pitaya/room/group/{roomId}` 写成 owner `serverId`，该键不挂租约，回收房间时一并删除。每个 room 进程约每 40 秒检查至多 32 个索引键和 32 个目录键。目录键已过期、且 owner 连续 4 分钟不在服务发现中时，在同一 etcd 事务里删除 `inst:{roomId}` Group 和索引键。owner 仍在服务发现中时保留 Group，续租中断后恢复的 owner 不会被误删。本 `serverId` 留下、本进程已不持有且没有目录键的 Group 会直接清理。未挂租约的旧目录键同样在 owner 连续 4 分钟离线后连同 Group 删除；旧版 owner 在线期间保持不变。本进程不在服务发现中或读取 etcd 失败时不清理，并重新计算离线时长。owner 与 etcd 失联超过宽限期后回来时，重挂目录会确认索引仍在；索引已被清理的房间直接丢弃，不再写回目录。本版本之前创建、没有索引键的 Group 无法判断 owner，目录键过期后仍需人工清理；owner 以本版本恢复该房后会补上索引。
- 大厅 Group 名仍为 `lobby`，与实例房并存。
- 每副本设不同稳定 ID（见下）。

### account

- 持有 SQLite 卷；第二副本抢同一文件或不共享数据 → **禁止**。账户、邮箱（附件与好友邮件）、好友、背包、商店、好友邀请进房与组队都挂在这个进程。
- 扩展前：`DATABASE_DRIVER` + 共享 DSN（Postgres/MySQL，见 `make up-postgres` / `make up-mysql` 与 [db-load-layer.md](./db-load-layer.md)），再考虑多副本。库表用版本化迁移，不要再靠 AutoMigrate。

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

# 实例房 sticky：双 room + 跨 frontend enter/say（create → roomId/serverId → enter → say）
# 也可只带 roomId（服务端 lookup）；带 serverId 时须与目录 owner 一致
make verify-instance-room

# 仅烟雾（假定已 up）
make cluster-smoke
make dual-room-smoke   # 会 up dual-room 并跑跨 frontend 烟雾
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
