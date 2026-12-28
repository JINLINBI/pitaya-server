#!/usr/bin/env bash
# 双 room 烟雾：compose 叠加 dual-room，验证跨 connector 广播在两个 room 副本下仍可用。
# 大厅成员存在 etcd Groups；无 roomId 且无 serverId 的请求发往服务发现 map 遍历到的第一个 room 副本，广播仍应到达另一 frontend 上的用户。
#
# 用法：
#   ./scripts/dual_room_smoke.sh
#   或 make verify-dual-room
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

export COMPOSE_FILES="-f docker-compose.yml -f docker-compose.dual-room.yml"
export HEALTH_URLS="http://127.0.0.1:18081/healthz http://127.0.0.1:18082/healthz http://127.0.0.1:18083/healthz http://127.0.0.1:18084/healthz http://127.0.0.1:18085/healthz"
export CLUSTER_SMOKE_UP="${CLUSTER_SMOKE_UP:-1}"

if [[ "$CLUSTER_SMOKE_UP" == "1" ]]; then
	echo "== dual-room cluster up =="
	# shellcheck disable=SC2086
	docker compose $COMPOSE_FILES up -d --build
fi

chmod +x ./scripts/wait_healthy.sh ./scripts/cluster_smoke.sh
./scripts/wait_healthy.sh
CLUSTER_SMOKE_UP=0 ./scripts/cluster_smoke.sh

echo "dual-room smoke ok (2×room + cross-frontend broadcast)"
echo "note: account 仍为单副本（SQLite）；勿对 account 水平扩展除非换共享 DB"
