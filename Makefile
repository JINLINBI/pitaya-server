.PHONY: build test luban new-service test-new-service up down rebuild logs ps wait-healthy cluster-smoke dual-room-smoke instance-room-smoke obs-check verify verify-dual-room verify-instance-room clean

build:
	go build -o bin/server ./cmd/server
	go build -o bin/client ./cmd/client

test:
	go test ./...

luban:
	./scripts/gen_luban.sh

# 生成业务服务骨架并挂载：make new-service NAME=inventory
new-service:
	@test -n "$(NAME)" || (echo "用法: make new-service NAME=<name>" >&2; exit 1)
	chmod +x ./scripts/new-service.sh
	./scripts/new-service.sh "$(NAME)"

# 脚手架 dry-run + 探测挂载自测（还原挂载文件）
test-new-service:
	chmod +x ./scripts/new-service_test.sh ./scripts/new-service.sh
	./scripts/new-service_test.sh

# --- 集群部署 ---

COMPOSE_DUAL := -f docker-compose.yml -f docker-compose.dual-room.yml

up:
	docker compose up -d --build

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

# 本机或已启动进程上检查 /readyz 与 /metrics；compose / BTA 仍探 /healthz
obs-check:
	chmod +x ./scripts/obs_check.sh
	./scripts/obs_check.sh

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

# 实例房：双 room + sticky serverId，跨 frontend enter/say
verify-instance-room: instance-room-smoke

clean:
	docker compose $(COMPOSE_DUAL) down -v --remove-orphans 2>/dev/null || docker compose down -v --remove-orphans
	rm -f bin/server bin/client
