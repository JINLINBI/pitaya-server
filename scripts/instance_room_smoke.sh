#!/usr/bin/env bash
# 实例房烟雾：双 room + 跨 connector。
# Alice 创建实例房并在同一会话再 enter → Bob 用 roomId+serverId 从另一 frontend 进入并同会话再 enter
# → Alice 重连后 enter、同会话再 enter 并 say → Bob 收到 onMessage。
# 随后 Carol 从另一 frontend 进房 → Alice kick → Carol 收到 onKicked 且会话已解绑。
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

echo "== alice creates instance room on $CONNECTOR_A and re-enters on the same session =="
go run ./cmd/client \
	--addr "$CONNECTOR_A" \
	--user "$ALICE" \
	--password "$PASS" \
	--register \
	--cluster \
	--create-room \
	--reenter-room \
	| tee "$ALICE_LOG"

ROOM_ID="$(grep -E '^room_id=' "$ALICE_LOG" | tail -1 | cut -d= -f2-)"
SERVER_ID="$(grep -E '^server_id=' "$ALICE_LOG" | tail -1 | cut -d= -f2-)"
if [[ -z "$ROOM_ID" || -z "$SERVER_ID" ]]; then
	echo "failed to parse room_id/server_id from alice create:" >&2
	cat "$ALICE_LOG" >&2
	exit 1
fi
if ! grep -q "^reentered $ROOM_ID on the same session$" "$ALICE_LOG"; then
	echo "alice did not re-enter on the creating session:" >&2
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
	--reenter-room \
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

if ! grep -q "^reentered $ROOM_ID on the same session$" "$BOB_LOG"; then
	echo "bob did not re-enter on the same session:" >&2
	cat "$BOB_LOG" >&2
	exit 1
fi

echo "== alice reconnects, enters twice on one session, and says (owner $SERVER_ID) =="
# 创建时的会话已断开；新会话先 enter，再在同一会话 enter 一次，随后 say 验证绑定仍有效。
go run ./cmd/client \
	--addr "$CONNECTOR_A" \
	--user "$ALICE" \
	--password "$PASS" \
	--cluster \
	--enter-room "$ROOM_ID" \
	--room-server "$SERVER_ID" \
	--reenter-room \
	--say "hello $TOKEN from alice"

if ! wait "$BOB_PID"; then
	echo "instance room smoke failed; bob log:" >&2
	cat "$BOB_LOG" >&2 || true
	exit 1
fi
trap - EXIT

echo "== carol enters via $CONNECTOR_B and waits to be kicked =="
# 用新玩家，避免 bob 上一个会话的异步断线退组把新会话移出房间。
CAROL="inst_carol_${SUFFIX}"
KICK_LOG="/tmp/pitaya_inst_kick_${SUFFIX}.log"
go run ./cmd/client \
	--addr "$CONNECTOR_B" \
	--user "$CAROL" \
	--password "$PASS" \
	--register \
	--cluster \
	--enter-room "$ROOM_ID" \
	--expect-kick \
	--timeout 30 \
	> "$KICK_LOG" 2>&1 &
BOB_PID=$!
trap cleanup EXIT

for _ in $(seq 1 60); do
	if grep -q "logged in as" "$KICK_LOG" 2>/dev/null; then
		break
	fi
	if ! kill -0 "$BOB_PID" 2>/dev/null; then
		break
	fi
	sleep 0.25
done
if ! grep -q "logged in as" "$KICK_LOG" 2>/dev/null; then
	echo "carol did not enter for kick:" >&2
	cat "$KICK_LOG" >&2 || true
	exit 1
fi
CAROL_UID="$(sed -n 's/^< connector\.bind .*"uid":"\([0-9]*\)".*/\1/p' "$KICK_LOG" | tail -1)"
if [[ -z "$CAROL_UID" ]]; then
	echo "failed to parse carol uid:" >&2
	cat "$KICK_LOG" >&2
	exit 1
fi

echo "== alice kicks carol ($CAROL_UID) via $CONNECTOR_A =="
go run ./cmd/client \
	--addr "$CONNECTOR_A" \
	--user "$ALICE" \
	--password "$PASS" \
	--cluster \
	--enter-room "$ROOM_ID" \
	--kick "$CAROL_UID"

if ! wait "$BOB_PID"; then
	echo "cross-frontend kick smoke failed; carol log:" >&2
	cat "$KICK_LOG" >&2 || true
	exit 1
fi
trap - EXIT

echo "instance-room smoke ok (directory routing + same-session re-enter + cross-frontend say + kick unbind)"
