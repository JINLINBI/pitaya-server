# 静态配置

本文汇总进程启动时读取的配置入口：**Pitaya 运行时 YAML**、**玩法模块开关**、以及与 Luban 表加载相关的约定。不含运行时热插拔或动态卸载模块。

## Pitaya 运行时 YAML

默认路径：`configs/pitaya.yaml`（可由 `PITAYA_CONFIG` 或 `--config` 覆盖）。

该文件主要承载 Pitaya 集群参数（etcd / NATS 等）。当前镜像可能未打包此文件，此时使用 Pitaya 内置默认，再由环境变量覆盖。详见文件头注释与 [docs/multi-replica.md](./multi-replica.md)。

## 玩法模块开关（`modules:`）

样例玩法（商店、邮箱、房间等）在**静态二进制**中编译，启动时根据开关决定是否：

- 在对应 `--type` 进程上注册 Pitaya handler / remote
- 在 `bootstrap` 中构造领域服务（需 DB 的模块）
- 加载该模块专属的 Luban 表（当前仅 `shop` → `tbshop.json`）

**缺省行为：** 配置段与环境变量都不写时，所有已登记样例模块**开启**，与关闭开关前的行为一致。

### 配置方式

**YAML**（`configs/pitaya.yaml`）：

```yaml
modules:
  shop: false
  mailbox: false
  room: false
```

**环境变量**（覆盖 YAML，适合未打包 YAML 的容器）：

| 变量 | 说明 |
|------|------|
| `PITAYA_MODULE_SHOP=0` | 关闭商店 |
| `PITAYA_MODULE_MAILBOX=0` | 关闭邮箱 |
| `PITAYA_MODULE_ROOM=0` | 关闭大厅与实例房 |
| `PITAYA_MODULE_FRIENDS=0` | 关闭好友 |
| `PITAYA_MODULE_INVENTORY=0` | 关闭背包 |
| `PITAYA_MODULE_ROOMINVITE=0` | 关闭好友邀请进房 |
| `PITAYA_MODULE_PARTY=0` | 关闭组队样例 |

合法值为 `0`/`1`、`true`/`false`、`on`/`off`、`yes`/`no` 等（见 `internal/modules/load.go` `parseSwitch`）。

**集群：** 同一部署内所有进程（connector、account、room 等）必须使用**相同**模块开关，否则路由与配置表不一致。

### 始终开启（不可写入 `modules:`）

`account`（注册/登录）、`connector.bind`、JWT、Luban 热更、`/healthz` `/readyz`、admin 与限流等平台能力**不受**模块开关影响。

### 可关闭的样例模块

| 模块 | 集群注册进程 | 客户端路由前缀（单体） | 集群三元组示例 |
|------|--------------|------------------------|----------------|
| `mailbox` | `account` | `mailbox.*` | `account.mailbox.*` |
| `friends` | `account` | `friends.*` | `account.friends.*` |
| `inventory` | `account` | `inventory.*` | `account.inventory.*` |
| `shop` | `account` | `shop.*` | `account.shop.*` |
| `room` | `room`（单体同在 monolith） | `room.*` | `room.room.*` |
| `roominvite` | `account` | `roominvite.*` | `account.roominvite.*` |
| `party` | `account` | `party.*` | `account.party.*` |

关闭后：对应路由**不注册**；客户端调用应得到**未知路由**。关闭**不会**删除数据库表，迁移仍会执行。

脚手架 `make new-service` 会把新服务登记进 `internal/modules/extra.go`，并纳入同一套开关（缺省开启）。

### 依赖（fail-closed）

某模块开启而其依赖关闭时，**启动失败**；不会自动打开被关依赖。

| 模块 | 需要 |
|------|------|
| `shop` | `inventory` |
| `roominvite` | `room`、`friends` |
| `party` | `room` |
| `mailbox` | 无启动依赖 |

`mailbox` 可与关闭的 `inventory` / `friends` 同时开启：无附件的收发仍可用；附件 send/claim 在背包关闭时失败；发给其他玩家在好友关闭时失败。详见 README「模块开关」。

### 典型组合：只关商店 / 邮箱 / 房间

```bash
# 仅关商店（背包仍开）
PITAYA_MODULE_SHOP=0 go run ./cmd/server --type monolith --port 3250

# 仅关邮箱
PITAYA_MODULE_MAILBOX=0 go run ./cmd/server --type monolith --port 3250

# 关房间（须同时关依赖 room 的 roominvite / party，否则 Validate 失败）
PITAYA_MODULE_ROOM=0 PITAYA_MODULE_ROOMINVITE=0 PITAYA_MODULE_PARTY=0 \
  go run ./cmd/server --type monolith --port 3250
```

集群 `--type room` 在 `room` 关闭时**必须**启动失败。独立 `--type` 在其 Host 模块全部关闭时同样失败，避免空健康进程。`account` / `connector` / `monolith` 在样例全关时仍可启动。

### Luban 表与模块

- `shop` 开启：必须有合法 `tbshop.json`（或集群快照中含该表）；缺文件或空/非法表拒绝加载。
- `shop` 关闭：允许缺失 `tbshop.json`，加载为空商店目录。
- 其他模块当前共用 `TbGlobalConfig` / `TbItem` 等全局表，无单独「模块表」映射；关模块只跳过服务装配与路由。

配置热更、集群快照与 `AllowMissingModuleTables` 的行为见 [docs/cfg-hot-reload.md](./cfg-hot-reload.md)。

### 启动日志

成功 `bootstrap` 后会打印模块摘要，例如：

```text
platform ready (...) modules_on=...,... modules_off=shop,mailbox
```

全部为开时为 `modules=all-on`。

## 其它常用环境变量

完整列表见 README「环境变量」与 `.env.example`。与模块无直接关系但常一起配置：

- `AUTH_JWT_SECRET` — 集群必填（≥16 字符）
- `LUBAN_DATA_DIR` — Luban JSON 目录（默认 `data/cfg`）
- `DATABASE_DSN` / `DATABASE_DRIVER` — 持久化（account / monolith 等）
- `ADMIN_TOKEN` — 开启配置热更 API 与 `/metrics`

## 相关文档

- [README.md](../README.md) — 模块开关概览与房间运维
- [docs/adding-a-service.md](./adding-a-service.md) — 新服务登记与模块目录
- [docs/cfg-hot-reload.md](./cfg-hot-reload.md) — Luban 热更与 `tbshop` 规则