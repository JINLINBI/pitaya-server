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

恢复会覆盖目标文件。必须先停写该库的进程，并去掉目标旁的 SQLite 旁路文件，否则旧 `-wal` 可能在下次打开时回放，把刚恢复的内容盖掉或弄坏。

`sqlitebak restore` / `make sqlite-restore` 会：确认目标库当前没有写连接，删除目标的 `-wal` / `-shm` / `-journal`，再覆盖主库文件。进程没停干净时会失败，提示先停写。

```bash
# 本地：先停掉占用 pitaya.db 的 server
FORCE=1 make sqlite-restore SRC=pitaya.bak.db DST=pitaya.db
# restore 会删除 pitaya.db-wal / pitaya.db-shm / pitaya.db-journal

# compose：先停 account，删掉卷里的主库与旁路文件，再拷回备份
docker compose stop account
docker compose run --rm --no-deps --entrypoint /bin/sh account -c \
  "rm -f /data/pitaya.db /data/pitaya.db-wal /data/pitaya.db-shm /data/pitaya.db-journal"
docker compose cp ./pitaya.bak.db account:/data/pitaya.db
docker compose start account
```

`sqlitebak restore` 默认拒绝覆盖已存在目标；脚本在 `FORCE=1` 时加 `--force`。compose 手工 `cp` 不会走 `sqlitebak`，所以必须自己删旁路文件。

## 注意

- 只用于 SQLite 文件，不要对 Postgres/MySQL DSN 跑这些命令
- 恢复后启动进程会再跑一遍未应用的版本化迁移
- 备份文件与源库一样含密码哈希，按密钥材料保管
