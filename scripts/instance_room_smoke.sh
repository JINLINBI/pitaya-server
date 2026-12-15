#!/usr/bin/env bash
# 实例房 sticky 烟雾：双 room + 跨 connector。
# Alice 创建实例房 → Bob 用 roomId+serverId 从另一 frontend 进入 → Alice say → Bob 收到 onMessage。
#
# 用法：
#   ./scripts/instance_room_smoke.sh
#   或 make verify-instance-room
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

COMPOSE_FILES="${COMPOSE_FILES:--f docker-compose.yml -f docker-compose.dual-room.yml}"
CONNECTOR_A="${CONNECTOR_A:-127.0.0.1:38080}"
CONNECTOR_B="${CONNECTOR_B:-127.0.0.1:38081}"
HEALTH_URLS="${HEALTH_URLS:-http://127.0.0.1:18081/healthz http://127.0.0.1:18082/healthz http://127.0.0.1:18083/healthz http://127.0.0.1:18084/healthz http://127.0.0.1:18085/healthz}"

compose() {
	# shellcheck disable=SC2086
	docker compose $COMPOSE_FILES "$@"
}

if [[ "${INSTANCE_SMOKE_UP:-1}" == "1" ]]; then
	echo "== dual-room cluster up =="
	compose up -d --build
	chmod +x ./scripts/wait_healthy.sh
	./scripts/wait_healthy.sh
fi

for u in $HEALTH_URLS; do
	if ! curl -sf "$u" >/dev/null; then
		echo "health check failed: $u" >&2
		exit 1
	fi
done

SUFFIX="${RANDOM}"
ALICE="inst_alice_${SUFFIX}"
BOB="inst_bob_${SUFFIX}"
PASS="smoke-secret"
TOKEN="inst_sticky_${SUFFIX}"
ALICE_LOG="/tmp/pitaya_inst_alice_${SUFFIX}.log"
BOB_LOG="/tmp/pitaya_inst_bob_${SUFFIX}.log"

echo "== alice creates instance room on $CONNECTOR_A =="
go run ./cmd/client \
	--addr "$CONNECTOR_A" \
	--user "$ALICE" \
	--password "$PASS" \
	--register \
	--cluster \
	--create-room \
	| tee "$ALICE_LOG"

ROOM_ID="$(grep -E '^room_id=' "$ALICE_LOG" | tail -1 | cut -d= -f2-)"
SERVER_ID="$(grep -E '^server_id=' "$ALICE_LOG" | tail -1 | cut -d= -f2-)"
if [[ -z "$ROOM_ID" || -z "$SERVER_ID" ]]; then
	echo "failed to parse room_id/server_id from alice create:" >&2
	cat "$ALICE_LOG" >&2
	exit 1
fi
echo "instance room_id=$ROOM_ID server_id=$SERVER_ID"

echo "== bob enters same room via $CONNECTOR_B and waits for say =="
go run ./cmd/client \
	--addr "$CONNECTOR_B" \
	--user "$BOB" \
	--password "$PASS" \
	--register \
	--cluster \
	--enter-room "$ROOM_ID" \
	--room-server "$SERVER_ID" \
	--expect-push "$TOKEN" \
	--timeout 30 \
	> "$BOB_LOG" 2>&1 &
BOB_PID=$!

cleanup() {
	kill "$BOB_PID" 2>/dev/null || true
}
trap cleanup EXIT

for _ in $(seq 1 60); do
	if grep -q "logged in as" "$BOB_LOG" 2>/dev/null; then
		break
	fi
	if ! kill -0 "$BOB_PID" 2>/dev/null; then
		echo "bob client exited early:" >&2
		cat "$BOB_LOG" >&2 || true
		exit 1
	fi
	sleep 0.25
done

if ! grep -q "logged in as" "$BOB_LOG" 2>/dev/null; then
	echo "bob did not finish enter in time:" >&2
	cat "$BOB_LOG" >&2 || true
	exit 1
fi

echo "== alice re-enters and says (sticky to $SERVER_ID) =="
# 创建者已在房内；再次 enter 幂等，再 say。
go run ./cmd/client \
	--addr "$CONNECTOR_A" \
	--user "$ALICE" \
	--password "$PASS" \
	--cluster \
	--enter-room "$ROOM_ID" \
	--room-server "$SERVER_ID" \
	--say "hello $TOKEN from alice"

if ! wait "$BOB_PID"; then
	echo "instance sticky smoke failed; bob log:" >&2
	cat "$BOB_LOG" >&2 || true
	exit 1
fi
trap - EXIT

echo "instance-room smoke ok (sticky serverId + cross-frontend say)"
