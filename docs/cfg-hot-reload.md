# 配置与热重载

Luban JSON 落在 `data/cfg`（`LUBAN_DATA_DIR`），运行时由 `internal/platform/cfg.Manager` 原子持有 `gen/cfg.Tables`。业务域通过 `cfg.Get` 闭包读**当前快照**，热更后无需重启进程。

## 表与限额

### `tbglobalconfig`（单例 `TbGlobalConfig`）

| 字段 | 用途 |
|------|------|
| `min_username_len` / `max_username_len` | `account` 注册用户名长度 |
| `max_friends` | `friends` 已接受好友上限（申请/接受前校验） |
| `max_mailbox_title_len` / `max_mailbox_body_len` | `mailbox` 标题/正文长度 |
| `max_mailbox_messages` | 每玩家邮件条数上限 |
| `default_list_limit` | friends / mailbox 列表默认 limit |
| `max_lobby_members` | `room` 大厅人数上限 |
| `max_chat_message_len` | 大厅 / 实例房聊天内容长度 |
| `max_instance_members` | 实例房人数上限（默认 8）；组队人数上限与此对齐 |
| `max_rooms_per_process` | 单进程实例房数量上限（默认 64） |
| `starting_currency` | 新玩家商店钱包起始余额（已有钱包不改） |

### `tbitem`（多行 `TbItem`）

| 字段 | 用途 |
|------|------|
| `id` | 道具 id（唯一） |
| `name` | 展示名 |
| `max_stack` | `inventory` 发放时堆叠上限；邮件附件数量也受此约束 |

### `tbshop`（多行 `TbShop`）

| 字段 | 用途 |
|------|------|
| `sku` | 商品 sku（唯一） |
| `item_id` | 对应 `TbItem.id`；加载时未知 id 则拒绝 |
| `price` | `shop.buy` 扣费；热更后下一单立即用新价 |
| `stock` | 全服库存上限；与持久化已售计数一起判定售罄 |
| `buy_limit` | 每玩家限购；与持久化已购计数一起判定超额 |

加载时各表 `Validate()`：**任一字段非法或整表为空则拒绝**；`Manager.Reload` 失败时**保留旧表**（fail-closed）。`shop` 模块开启时缺少 `tbshop.json` 会拒绝加载，启动、Reload 与集群快照都适用。只有关闭 `shop`（`modules.shop: false` 或 `PITAYA_MODULE_SHOP=0`）时才允许缺失，并加载为空商店目录；文件存在但空/非法仍拒绝。集群各进程应使用相同的模块开关。升级前只有 global + item 的集群快照需先补上 `tbshop.json`。`summary` 含 `item_count`、`shop_count` 与实例房上限，便于核对目录行数。

扩表：改 `data/cfg/*.json` + `gen/cfg`（有 Luban 时跑 `scripts/gen_luban.sh`），并补校验与域读取。新服务可用 `make new-service NAME=... LUBAN=1` 生成一张多行表，缺表规则与 `tbshop` 相同。集群已有存储快照时，新增表必须先进入该快照：在旧版本进程的 `LUBAN_DATA_DIR` 放入新文件并 reload，再升级到包含新表的版本，否则启动时的快照校验会失败。

## 本机热更

```bash
export ADMIN_TOKEN=dev-admin
# 改 data/cfg/tbglobalconfig.json 后：
curl -sS -X POST "http://127.0.0.1:8008/admin/cfg/reload" \
  -H "X-Admin-Token: $ADMIN_TOKEN"
# → {"status":"reloaded","hash":"...","summary":{"max_friends":50,...}}

# 只读当前哈希与摘要（核对各节点是否同一份）：
curl -sS "http://127.0.0.1:8008/admin/cfg" \
  -H "X-Admin-Token: $ADMIN_TOKEN"
# → {"hash":"...","summary":{"max_friends":50,...}}
```

未设 `ADMIN_TOKEN` 时不暴露上述路由。reload 仍只接受 POST，鉴权与从前相同（`X-Admin-Token`）。坏 JSON / 校验失败返回 500，进程继续用上一份配置。单体不连 NATS / etcd 快照，行为与从前相同。

## 可选文件监听

`CFG_WATCH=1` 时 bootstrap 对 `LUBAN_DATA_DIR` 启用 `fsnotify`（写 JSON 后约 200ms 去抖自动 `Reload`）。适合本机开发；集群里**只需改一个节点的文件并让该节点 Reload**（admin 或 watch），其余进程走下面的快照广播。

## 集群（多节点）

每个进程各自持有内存表。compose / 镜像默认把 `data/cfg` 打进各容器，**没有**共享配置卷，所以只通知「请再读本地盘」不够：peer 必须拿到**同一份已校验快照**。

集群进程启动时（`connector` / `room` / `account`）会：

1. 连 `PITAYA_NATS_URL`，订阅 `pitaya.cfg.snapshot`。
2. 连 `PITAYA_ETCD_ENDPOINTS`，读取 `pitaya/cfg/snapshot`。若已有快照则校验后应用到内存（并写回本机 `LUBAN_DATA_DIR`，同时删除快照中不存在的本地 `*.json`）；校验或拉取失败 **fail-closed**，进程启动失败，当前表与本地文件都不改，避免后加入节点停在镜像内旧表。etcd 尚无快照时，把本机已校验磁盘表用 **PutIfAbsent** 写成集群快照；若并发节点已写入，则改为应用 etcd 里的当前修订，不会用过期种子盖掉更新快照。
3. 应用远端 / 拉取到的快照时**不再向外广播**，也**不写回 etcd**。成功应用且落盘完成后本机 `LUBAN_DATA_DIR` 的 JSON 集合与快照一致，这样后续本地 Reload 或 `CFG_WATCH` 不会把残留文件哈希后写回 etcd。
4. 运行中 watch `pitaya/cfg/snapshot`，并以约 15s 周期再 CatchUp：只应用校验通过且修订号不旧于本机已应用修订的快照。错过 NATS 广播时不必等重启或下一次广播。watch 通道关闭后会再 CatchUp 并重开 watch；重开失败时周期 CatchUp 仍继续，直到进程关闭。运行中拉取/校验失败保留旧表并打日志，不把进程拉死。

任一节点在 **admin reload 或 CFG_WATCH** 本地加载成功后：

1. 校验通过后把当前目录下 `*.json` 与内容哈希写入 etcd（持久化失败则**不切换**本机表）。
2. 本机原子切换到新表。
3. 把同一份快照发到 NATS。
4. 其他节点校验哈希与表；通过则切换内存表，写回本机磁盘，并删除快照中不存在的本地 `*.json`。校验失败 **fail-closed**：保留旧表，不写盘、不删文件。落盘或清理失败时仍切换内存表，保持集群一致，并把磁盘记为过期。同 hash 的后续 CatchUp / 广播会重试落盘，直到磁盘与内存快照一致。磁盘过期期间，admin reload 先补写该快照（覆盖此期间的本地改动）并返回错误，不写 etcd、不广播。补写成功时错误会说明磁盘已修复，需要重新修改文件后再 reload 一次。`CFG_WATCH` 触发的 reload 直接拒绝。磁盘内容已与内存快照一致时，reload 照常执行。失败与恢复都会打日志。
5. 本机 watch 若因写盘再次 Reload，哈希未变则不再持久化、不再发通知，避免回环。

空 etcd 的首次集群启动会发布当前已校验快照，后续节点启动即可拉到同一份表。仍保留 Reload / CatchUp / ApplyRemote 的串行锁；CatchUp 发现拉取期间本机表已变化会重试，避免过期 Get 盖掉更新的 NATS 快照。

因此热更步骤收成：

1. 把新 JSON 放到**任意一台**的 `LUBAN_DATA_DIR`（或只改那一台的文件）。
2. 对该节点 `POST /admin/cfg/reload`，或依赖该节点的 `CFG_WATCH=1`。
3. 用各节点 `GET /admin/cfg` 的 `hash` / `summary` 核对；也可用 friends/mailbox 限额或大厅人数做 smoke。

仍可逐节点 reload，但集群一致性靠「etcd 当前快照 + NATS 广播」。广播失败时本机表已经生效且 etcd 已写入，admin 返回错误，可对同一节点再 POST 一次（未改文件也会重发快照）。后加入或重启的节点启动时从 etcd 拉取，不再依赖自己镜像里的旧 `data/cfg`。

单体 / standalone **不**订阅、不广播、不读写 etcd 快照。

## 域如何读 cfg

对照 `account.NewService(..., cfg.Get)`：构造注入 `func() *gencfg.Tables`，用例内每次调用取快照。`friends` / `mailbox` / `room` / `inventory`（读 `TbItem`）/ `shop`（读 `TbShop` 与 `starting_currency`）同模式。domain **不** import Pitaya，也**不**直接读环境变量。

单测：给 `atomic.Pointer[Tables]` 换指针即可模拟热更（见 `cfg_limits_test.go`、`inventory` 的 `TestGrantRespectsReloadMaxStack`）。集群通知的单元证明见 `internal/platform/cfg` 的 `TestClusterNotifyAppliesSameSnapshot`；后加入节点拉取见 `TestCatchUpAppliesStoredSnapshot`；空存储首启种子见 `TestSeedIfEmptyPublishesLocalSnapshot`；运行中追上更新快照见 `TestRuntimeWatchCatchUpAppliesNewerSnapshot`；watch 关闭后仍追上见 `TestRuntimeCatchUpContinuesAfterWatchClosed`；远端快照删除本地多余 JSON 见 `TestApplyRemotePrunesLeftoverJSON`，校验失败保留残留文件见 `TestApplyRemoteFailClosedKeepsLeftoverFiles`；落盘失败后的拒绝 reload 与补写见 `TestReloadRefusesStaleDiskAfterFailedSnapshotWrite`、`TestCatchUpSameHashRetriesFailedSnapshotWrite`（内存存储，不依赖真 NATS / etcd）。

业务 smoke（单体，已 bind，非 `PITAYA_ENV=production`）：`inventory.grant` → `inventory.list` → `inventory.consume`；热更抬高 `max_stack` 后可再 grant。生产环境客户端 `grant` 返回 403，正式奖励应服务端调 `domain/inventory.Grant`。商店：`shop.list` → `shop.buy`（新玩家用 `starting_currency`，无生产发币路由）；热更改价后下一单按新价扣费，已购记录保留。邮箱：`mailbox.send` 可附带背包道具（`item_id`/`quantity`），收件人 `mailbox.claim` 入账；可选 `recipient` 发给已接受好友，缺省仍发给自己。好友邀请进房与组队路由见 README 客户端路由。
