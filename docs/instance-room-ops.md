# 实例房运维边界（etcd Groups / 目录 / 清理）

本文说明集群实例房在 etcd 上的**自动清理边界**、**宽限期与分区行为**、**`GET /admin/ops` 应看什么**，以及何时需要**人工清理**无索引的残留 Group。实现细节见 [multi-replica.md](./multi-replica.md) 实例房章节；健康与指标见 [observability.md](./observability.md)。

## etcd 键一览

| 前缀 | 含义 |
|------|------|
| `pitaya/room/loc/{roomId}` | 实例房目录（正常为挂租约；升级前可能存在未挂租约的旧键） |
| `pitaya/room/group/{roomId}` | Group 归属索引（**不挂租约**），值为 owner 的 `serverId` |
| `{groupsPrefix}groups/inst:{roomId}` | Pitaya etcd Groups 中的实例房（默认 `groupsPrefix=pitaya/` → `pitaya/groups/inst:…`） |
| `{sdPrefix}servers/room/{serverId}` | room 副本在服务发现中的注册键 |

`groupsPrefix` / `sdPrefix` 来自 Pitaya 配置（环境变量通常与 `PITAYA_ETCD_ENDPOINTS` 共用同一 etcd）。room 进程在 Groups 与 SD **共用 etcd 且前缀一致**时才会开启后台清理。

## 时间常量（与代码一致）

| 常量 | 值 | 运维含义 |
|------|-----|----------|
| `LocatorLeaseTTL` | **2 分钟** | 目录租约 TTL；也是同一 `serverId` 冷启动后仍能按目录恢复的窗口 |
| `LocatorRefreshInterval` | **约 40 秒** | 续租与目录回写周期；后台清理扫描周期相同 |
| `ownerGoneGrace` | **4 分钟** | 某 `serverId` 连续不在服务发现中多久后，其它 room 副本才可删除其索引/GROUP/无租约旧目录键 |

`GET /admin/ops` 中 `room.locator`（或仅 `locator`）会回传 `lease_ttl_sec`、`owner_gone_grace_sec`、`cleanup_interval_sec`，便于值班对照。

## 自动清理会做什么

每个 room 进程约每 40 秒各扫至多 **32** 个索引键与 **32** 个目录键（轮询游标，全键 eventually 覆盖）：

1. **有索引、无目录、owner 已离线 ≥ 4 分钟**：在同一 etcd 事务里删 `inst:{roomId}` Group（含成员子键）与 `pitaya/room/group/{roomId}`。owner 仍在服务发现中时**不删**。
2. **本 `serverId` 的索引仍在，但本进程已不持有该房且无目录**：删 Group 与索引（覆盖重启后过期、或 `GroupDelete` 失败等残留）。
3. **无租约的旧目录键，owner 离线 ≥ 4 分钟**：删目录键、Group 与索引（滚动升级期间仍在线的旧 owner 不会被删）。

下列情况**不会**自动删除，属于运维边界：

- **升级前创建、从未写过索引的 Group**：目录键过期后无法推断 owner，后台清理**故意跳过**，避免误删仍可能有玩家的房。
- **本 room 副本不在服务发现中**：不清理任何 foreign owner，并**清零**离线计时（防止脑裂时误删）。
- **任一轮 etcd 读失败或 sweep 间隔异常拉长（> 约 80 秒）**：结束本轮并**重新**累计 owner 离线时长。
- **owner 与 etcd 长时间失联后恢复**：若索引已被清掉，进程会**丢弃**该房且不再写回目录（成员关系已丢，恢复空房无意义）。

## 网络分区与 etcd 故障

```mermaid
flowchart LR
  subgraph roomA [room 副本 A]
    sweepA[后台 sweep]
  end
  subgraph etcd [etcd]
    keys[目录 / 索引 / Groups]
  end
  subgraph sd [服务发现键]
  end
  roomA -->|读 SD + 事务删除| etcd
  sweepA -->|本机不在 SD| skip[跳过 foreign 清理]
```

- **room 看不见 etcd**：`room: lease cleanup failed` 约每分钟一条；`/admin/ops` 可能长期看不到变化；**不要**在外部脚本强行删键，先恢复 etcd 连通。
- **room 能看见 etcd 但本进程未注册到 SD**（发布中途、配置错误）：foreign 清理暂停，宽限期计时重置。
- **仅 NATS / 业务 RPC 分区**：目录与 Groups 仍以 etcd 为准；关注 `pitaya_internal_rpc_errors_total` 与 `internal_rpc_errors`（`checkbind` / `clearinstbind` / `bind_check`）。
- **owner 进程活着但 SD 键消失超过 4 分钟**：存在误删其 Group 的理论风险（极端运维事故）；发布时应保证 SIGTERM 后排空、且 `PITAYA_REQUIRE_STABLE_SERVER_ID=1` 下 ID 稳定。

## PR #64 租约清理之后建议监控什么

在 **`ADMIN_TOKEN` 已配置**的前提下，对各 **room** 与 **connector** 副本周期性拉取 `GET /admin/ops`（与 [observability.md](./observability.md) 相同鉴权），并对照 Prometheus：

| 信号 | 位置 | 含义 / 动作 |
|------|------|-------------|
| `has_lost_groups` | `room.locator` | 本进程曾把房间记入 `lostGroups`（例如换租约时发现索引已不存在）；与**其它** room 副本日志里的 `room: deleted leftover group` 不是同一信号 |
| `uncertain_rooms` / `pending_reattach` | `room.locator` | 目录写入或换租约未决；非空持续数分钟 → 查 etcd 与 `room locator lease recovery failed` 结构化日志 |
| `rebind_pending` | `room` | 本机重绑目录排队；实例房流量异常时可对照 |
| `leftover_members` / `leftover_retry_pending` | `room` | leftover 退组重试积压 |
| `session_recheck.last_skipped` / `last_skip_reason` | connector / 单体 frontend | 账户复查跳过（常为 `checkbind` 503）；排查 account 与网络 |
| `session_recheck.total_kicked` | frontend | 禁用账户踢线累计 |
| `cfg.disk_pending` / `pitaya_cfg_disk_pending` | 任意 | 配置快照未落盘 |
| `internal_rpc_errors` / `pitaya_internal_rpc_errors_total` | 任意 | 三条内部 RPC 失败；滚动发布期间可短暂升高 |

发布后冒烟：`make verify-instance-room` 或手工 create → enter → say → kick；并观察 5–10 分钟内上述字段是否回落。

## 人工清理：无索引的残留 Group

仅针对 **PR #64 之前**留下的 `inst:{roomId}` Group（**无** `pitaya/room/group/{roomId}`，且**无** `pitaya/room/loc/{roomId}`）。当前版本创建的房会先写索引再 `GroupCreate`，不应再产生此类残留。

### 风险

- 误删**仍有玩家**的 Group → 广播与成员关系异常，会话绑定需靠玩家重新 `enter` 或断线清理。
- 与线上下一轮 **Create** 竞态（极短窗口）→ 先停流量或选低峰。
- 多副本同时手工删 → 事务清理本已防并发；手工删键无事务保护，**只在一台运维机执行**。

### 建议流程

1. 确认集群已普遍运行含组索引的版本（含 #64+），且观察 **≥ 4 分钟**无目录键（避免与自动清理抢跑）。
2. 运行审计脚本（默认 **dry-run**）：

```bash
export PITAYA_ETCD_ENDPOINTS=127.0.0.1:2379   # 与集群一致
./scripts/etcd_inst_orphan_audit.sh             # 仅列出候选
./scripts/etcd_inst_orphan_audit.sh --apply     # 删键前会要求输入 APPLY
```

3. 删后抽查：`etcdctl get pitaya/room/loc/ --prefix --keys-only`、`etcd_inst_orphan_audit.sh` 无候选；`make cluster-smoke` 或大厅 + 实例房路径。
4. **不要**对仍有 `pitaya/room/group/` 或挂租约目录键的房间执行 `--apply`；脚本默认会跳过。

### 无租约旧目录键

一般由 room 后台在 owner 离线 **4 分钟**后删除。若需提前介入，应先确认 owner 已下线且目录值未挂租约（`etcdctl get` 看 `lease` 为 0），并优先让副本恢复连通、等待一个 `owner_gone_grace` 周期；强行删除的语义与自动 `sweepLegacy` 相同，仍建议用日志核对 owner `serverId`。

## 相关脚本

| 脚本 | 作用 |
|------|------|
| [scripts/etcd_inst_orphan_audit.sh](../scripts/etcd_inst_orphan_audit.sh) | 列出 / 可选删除无索引、无目录的 `inst:*` Group |
| [scripts/obs_check.sh](../scripts/obs_check.sh) | `/healthz`、`/readyz`、`/metrics` |
| `make verify-instance-room` | 实例房端到端验收 |