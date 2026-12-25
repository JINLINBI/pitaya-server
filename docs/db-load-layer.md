# 数据库加载层

默认仍为 **SQLite**（`DATABASE_DSN=pitaya.db` / `DATABASE_DRIVER=sqlite`）。驱动层已支持 mysql/postgres。本地默认 compose / BTA 仍走 SQLite；共享库用 overlay 或环境变量切换。

## 分层

```text
env.Settings          DATABASE_* → 运行时配置
platform/db           Config / Open / OpenMemory（无业务实体依赖）
store                 版本化迁移 + 仓储构造（Open / OpenMemory）
store/migrate         按 driver 执行 sql/{sqlite,postgres,mysql}
bootstrap             NeedDB 时 store.Open → domain.Service（monolith / account / 登记为需库的独立 --type）
domain/*/repository   只持有 *gorm.DB，不负责打开/迁移
```

| 职责 | 归属 |
|------|------|
| 选 dialector、打开连接 | `internal/platform/db` |
| 版本化迁移 SQL | `internal/store/migrate/sql/<driver>/`（当前到 `005_party`） |
| 实体清单（对照用） | `store.Models()` |
| `NewRepository` | `store.Open`（一次装配） |
| `NewService` + JWT/cfg | `bootstrap.Init` |

`platform/db` **不** import `domain/*`。`db.Migrate`（GORM AutoMigrate）仅留给领域单测给单表建结构；**进程启动走版本化迁移**，不再 AutoMigrate。

启动时 `store.Open` 会 `migrate.Up`。`001_init` 使用 `IF NOT EXISTS`，因此历史上由 AutoMigrate 建出的本地 SQLite 库可以直接启动，已有行会保留。关闭某个玩法模块**不会**跳过迁移，也**不会**删对应表。

## 迁移 runbook

进程启动自动 apply 尚未执行的 up。也可手工：

```bash
# 默认读 DATABASE_DRIVER / DATABASE_DSN（缺省 sqlite / pitaya.db）
make migrate-status
make migrate-up
make migrate-down          # 回滚最近 1 个版本
go run ./cmd/migrate --steps 1 down
```

约定：

1. 新迁移文件：`internal/store/migrate/sql/{sqlite,postgres,mysql}/00N_name.up.sql` 与对应 `.down.sql`
2. 三个 driver 都要有同一版本号
3. 回滚会执行 down SQL 并删除 `schema_migrations` 记录；**down 会丢该版本引入的表/列**，生产先备份
4. 已应用的版本不会重跑；改历史 SQL 不会自动修正已有库

查看当前版本：表 `schema_migrations`。

## Postgres / MySQL

本机或容器均可：

```bash
# 单体
DATABASE_DRIVER=postgres \
DATABASE_DSN='host=127.0.0.1 user=pitaya password=pitaya dbname=pitaya port=5432 sslmode=disable' \
AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250

DATABASE_DRIVER=mysql \
DATABASE_DSN='pitaya:pitaya@tcp(127.0.0.1:3306)/pitaya?charset=utf8mb4&parseTime=True&loc=Local' \
AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250
```

本地集群 overlay（只改 account 的 DSN，并拉起对应数据库；**不改**默认 `make up`、不改 BTA 模板）：

```bash
make up-postgres
# 或
make up-mysql
```

等价：

```bash
docker compose -f docker-compose.yml -f docker-compose.postgres.yml up -d --build
docker compose -f docker-compose.yml -f docker-compose.mysql.yml up -d --build
```

account 仍建议单副本，直到确认共享库与迁移流程。Postgres / MySQL 备份用数据库自带工具，例如：

```bash
pg_dump -h 127.0.0.1 -U pitaya pitaya > pitaya.sql
mysqldump -h 127.0.0.1 -u pitaya -p pitaya > pitaya.sql
```

SQLite 备份见 [sqlite-backup.md](./sqlite-backup.md)。

## 新增表

1. 在 domain 增加实体与 `Repository`
2. 在 `internal/store/store.go` 的 `Models()` 追加实体，并在 `Store` 增加仓储字段
3. 新增同一版本的 sqlite/postgres/mysql up/down SQL
4. 在 `bootstrap` 用该仓储构造 `domain.Service`

脚手架 `make new-service` 默认会改 `store` 的 `scaffold:*` 标记块（Models / 仓储字段 / fromDB）。**脚手架目前不生成迁移 SQL**，新持久化表必须手写迁移，否则启动后没有表。仅生成骨架时用 `./scripts/new-service.sh NAME --no-wire`。可对照已挂载的 `mailbox` / `friends`。

## 单测

- 连接层：`go test ./internal/platform/db/`
- 迁移：`go test ./internal/store/migrate/`
- 仓储装配：`go test ./internal/store/`（`OpenMemory` 走版本化迁移）
- 领域用例：可用 `db.OpenMemory` + `db.Migrate(&YourModel{})`，或直接 `store.OpenMemory`
