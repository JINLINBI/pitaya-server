# 数据库加载层

默认仍为 **SQLite**（`DATABASE_DSN=pitaya.db` / `DATABASE_DRIVER=sqlite`）。驱动层已支持 mysql/postgres，但仓库不附带对应 compose/BTA overlay。

## 分层

```text
env.Settings          DATABASE_* → 运行时配置
platform/db           Config / Open / Migrate / OpenMemory（无业务实体依赖）
store                 Models() + 仓储构造（Open / OpenMemory）
bootstrap             NeedDB 时 store.Open → domain.Service
domain/*/repository   只持有 *gorm.DB，不负责打开/迁移
```

| 职责 | 归属 |
|------|------|
| 选 dialector、打开连接 | `internal/platform/db` |
| AutoMigrate 实体清单 | `store.Models()` |
| `NewRepository` | `store.Open`（一次装配） |
| `NewService` + JWT/cfg | `bootstrap.Init` |

`platform/db` **不** import `domain/*`，避免「连接层 ↔ 业务表」纠缠，单测可只测 dialector / 内存库。

## 新增表

1. 在 domain 增加实体与 `Repository`
2. 在 `internal/store/store.go` 的 `Models()` 追加实体，并在 `Store` 增加仓储字段
3. 在 `bootstrap` 用该仓储构造 `domain.Service`

脚手架 `make new-service` 默认会改 `store` 的 `scaffold:*` 标记块（Models / 仓储字段 / fromDB）。仅生成骨架时用 `./scripts/new-service.sh NAME --no-wire`。可对照已挂载的 `mailbox` / `friends`。

## 单测

- 连接层：`go test ./internal/platform/db/`
- 仓储装配：`go test ./internal/store/`（`OpenMemory`）
- 领域用例：可用 `db.OpenMemory` + `db.Migrate(&YourModel{})`，或直接 `store.OpenMemory`
