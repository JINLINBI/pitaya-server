# SQLite 备份与恢复

默认库是本地文件（`DATABASE_DSN=pitaya.db`；compose 里 account 为 `/data/pitaya.db`）。Postgres / MySQL 请用 `pg_dump` / `mysqldump`，见 [db-load-layer.md](./db-load-layer.md)。

## 备份（可在线）

`VACUUM INTO` 写出一致性副本，源库可以仍被进程打开：

```bash
make sqlite-backup SRC=pitaya.db DST=pitaya.bak.db
# 或
./scripts/sqlite_backup.sh pitaya.db pitaya.bak.db
go run ./cmd/sqlitebak backup --src pitaya.db --dst pitaya.bak.db
```

compose 集群（account 卷挂在容器 `/data`）可先把库文件拷出再备份：

```bash
docker compose cp account:/data/pitaya.db ./pitaya.db
./scripts/sqlite_backup.sh ./pitaya.db ./pitaya.bak.db
```

目标文件必须事先不存在。

## 恢复（先停写）

恢复会覆盖目标文件，**先停**单体或 account 进程，避免写一半的库：

```bash
# 本地
# 停掉占用 pitaya.db 的 server 后再：
FORCE=1 make sqlite-restore SRC=pitaya.bak.db DST=pitaya.db

# compose：先停 account，再把文件放回卷
docker compose stop account
docker compose cp ./pitaya.bak.db account:/data/pitaya.db
docker compose start account
```

`sqlitebak restore` 默认拒绝覆盖已存在目标；脚本在 `FORCE=1` 时加 `--force`。

## 注意

- 只用于 SQLite 文件，不要对 Postgres/MySQL DSN 跑这些命令
- 恢复后启动进程会再跑一遍未应用的版本化迁移
- 备份文件与源库一样含密码哈希，按密钥材料保管
