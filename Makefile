.PHONY: build test luban new-service test-new-service up up-postgres up-mysql down rebuild logs ps wait-healthy cluster-smoke dual-room-smoke instance-room-smoke obs-check orphan-audit verify verify-dual-room verify-instance-room migrate-up migrate-down migrate-status sqlite-backup sqlite-restore clean

build:
	go build -o bin/server ./cmd/server
	go build -o bin/client ./cmd/client

test:
	go test ./...

luban:
	./scripts/gen_luban.sh

# 生成业务服务骨架并挂载：make new-service NAME=inventory
# 独立 backend：make new-service NAME=quest TYPE=quest
# room 风格 Group/sticky：make new-service NAME=arena KIND=group
# 额外生成 Luban 表：make new-service NAME=quest LUBAN=1
new-service:
	@test -n "$(NAME)" || (echo "用法: make new-service NAME=<name> [TYPE=<backend>] [KIND=db|group] [LUBAN=1]" >&2; exit 1)
	chmod +x ./scripts/new-service.sh
	./scripts/new-service.sh "$(NAME)" $(if $(TYPE),--type "$(TYPE)",) $(if $(KIND),--kind "$(KIND)",) $(if $(filter 1 true yes,$(LUBAN)),--luban,)

# 脚手架 dry-run + 探测挂载自测（还原挂载文件）
test-new-service:
	chmod +x ./scripts/new-service_test.sh ./scripts/new-service.sh
	./scripts/new-service_test.sh

# --- 集群部署 ---

COMPOSE_DUAL := -f docker-compose.yml -f docker-compose.dual-room.yml

up:
	docker compose up -d --build

# account 改连 Postgres；默认 make up 仍是 SQLite
up-postgres:
	docker compose -f docker-compose.yml -f docker-compose.postgres.yml up -d --build

# account 改连 MySQL；默认 make up 仍是 SQLite
up-mysql:
	docker compose -f docker-compose.yml -f docker-compose.mysql.yml up -d --build

up-dual-room:
	docker compose $(COMPOSE_DUAL) up -d --build

down:
	docker compose down --remove-orphans

rebuild:
	docker compose up -d --build --force-recreate

logs:
	docker compose logs -f --tail=200

ps:
	docker compose ps

wait-healthy:
	chmod +x ./scripts/wait_healthy.sh
	./scripts/wait_healthy.sh

# 本机或已启动进程上检查 /readyz 与 /metrics（需 ADMIN_TOKEN）；compose / BTA 仍探 /healthz
obs-check:
	chmod +x ./scripts/obs_check.sh
	./scripts/obs_check.sh

# 列出无目录、无 group 索引的 inst:* Group（默认 dry-run；见 docs/instance-room-ops.md）
orphan-audit:
	chmod +x ./scripts/etcd_inst_orphan_audit.sh
	./scripts/etcd_inst_orphan_audit.sh

cluster-smoke:
	chmod +x ./scripts/cluster_smoke.sh
	./scripts/cluster_smoke.sh

dual-room-smoke:
	chmod +x ./scripts/dual_room_smoke.sh
	./scripts/dual_room_smoke.sh

instance-room-smoke:
	chmod +x ./scripts/instance_room_smoke.sh
	./scripts/instance_room_smoke.sh

# 默认验收路径：拉起集群 → 等健康 → 跨 frontend 广播烟雾
verify: up wait-healthy cluster-smoke

# 双 room：etcd Groups 下第二 room 副本 + 跨 frontend 广播
verify-dual-room: dual-room-smoke

# 实例房：双 room，跨 frontend enter/重进/say/kick
verify-instance-room: instance-room-smoke

migrate-up:
	go run ./cmd/migrate up

migrate-down:
	go run ./cmd/migrate down

migrate-status:
	go run ./cmd/migrate status

sqlite-backup:
	chmod +x ./scripts/sqlite_backup.sh
	./scripts/sqlite_backup.sh $(SRC) $(DST)

sqlite-restore:
	chmod +x ./scripts/sqlite_restore.sh
	./scripts/sqlite_restore.sh $(SRC) $(DST)

clean:
	docker compose $(COMPOSE_DUAL) down -v --remove-orphans 2>/dev/null || docker compose down -v --remove-orphans
	docker compose -f docker-compose.yml -f docker-compose.postgres.yml down -v --remove-orphans 2>/dev/null || true
	docker compose -f docker-compose.yml -f docker-compose.mysql.yml down -v --remove-orphans 2>/dev/null || true
	rm -f bin/server bin/client
