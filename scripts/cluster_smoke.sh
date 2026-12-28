#!/usr/bin/env bash
# 集群烟雾验收：健康检查 + 双 connector 跨前端广播。
# 用法：
#   ./scripts/cluster_smoke.sh          # 假定 compose 已启动
#   CLUSTER_SMOKE_UP=1 ./scripts/cluster_smoke.sh  # 自动 up + wait
# 可选环境变量：
#   CONNECTOR_A=127.0.0.1:38080  CONNECTOR_B=127.0.0.1:38081
#   HEALTH_URLS="http://127.0.0.1:18081/healthz ..."
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

COMPOSE_FILES="${COMPOSE_FILES:-}"
compose() {
	if [[ -n "$COMPOSE_FILES" ]]; then
		# shellcheck disable=SC2086
		docker compose $COMPOSE_FILES "$@"
	else
		docker compose "$@"
	fi
}

if [[ "${CLUSTER_SMOKE_UP:-0}" == "1" ]]; then
	echo "== docker compose up =="
	compose up -d --build
	chmod +x ./scripts/wait_healthy.sh
	./scripts/wait_healthy.sh
fi

CONNECTOR_A="${CONNECTOR_A:-127.0.0.1:38080}"
CONNECTOR_B="${CONNECTOR_B:-127.0.0.1:38081}"

if [[ -n "${HEALTH_URLS:-}" ]]; then
	# shellcheck disable=SC2206
	health_urls=($HEALTH_URLS)
else
	health_urls=(
		"http://127.0.0.1:18081/healthz"
		"http://127.0.0.1:18082/healthz"
		"http://127.0.0.1:18083/healthz"
		"http://127.0.0.1:18084/healthz"
	)
fi
for u in "${health_urls[@]}"; do
	if ! curl -sf "$u" >/dev/null; then
		echo "health check failed: $u" >&2
		echo "hint: run 'make up' (or CLUSTER_SMOKE_UP=1 make cluster-smoke), then retry" >&2
		exit 1
	fi
done

SUFFIX="${RANDOM}"
ALICE="smoke_alice_${SUFFIX}"
BOB="smoke_bob_${SUFFIX}"
PASS="smoke-secret"
TOKEN="cross_fe_${SUFFIX}"

# /readyz 可能早于 TCP 监听与服务发现就绪，对每个 connector 重试一次完整的注册、登录、绑定和进大厅。
probe_connector() {
	local name="$1" addr="$2" i
	local log="/tmp/pitaya_smoke_probe_${name}_${SUFFIX}.log"
	for i in $(seq 1 10); do
		if go run ./cmd/client \
			--addr "$addr" \
			--user "smoke_probe_${SUFFIX}_${name}${i}" \
			--password "$PASS" \
			--register \
			--cluster \
			</dev/null > "$log" 2>&1; then
			echo "connector $addr ready"
			return 0
		fi
		echo "connector $addr not ready yet (attempt $i/10)"
		sleep 1
	done
	echo "cluster probe failed on $addr:" >&2
	cat "$log" >&2 || true
	return 1
}

probe_connector a "$CONNECTOR_A" || exit 1
probe_connector b "$CONNECTOR_B" || exit 1

echo "== cross-frontend broadcast: bob waits on $CONNECTOR_B, alice sends on $CONNECTOR_A =="

# Bob 先上线并等待 push（后台）
go run ./cmd/client \
	--addr "$CONNECTOR_B" \
	--user "$BOB" \
	--password "$PASS" \
	--register \
	--cluster \
	--expect-push "$TOKEN" \
	--timeout 30 \
	> "/tmp/pitaya_smoke_bob_${SUFFIX}.log" 2>&1 &
BOB_PID=$!

cleanup() {
	kill "$BOB_PID" 2>/dev/null || true
}
trap cleanup EXIT

# 等 bob 完成 join（日志出现 logged in）
for _ in $(seq 1 60); do
	if grep -q "logged in as" "/tmp/pitaya_smoke_bob_${SUFFIX}.log" 2>/dev/null; then
		break
	fi
	if ! kill -0 "$BOB_PID" 2>/dev/null; then
		echo "bob client exited early:" >&2
		cat "/tmp/pitaya_smoke_bob_${SUFFIX}.log" >&2 || true
		exit 1
	fi
	sleep 0.25
done

if ! grep -q "logged in as" "/tmp/pitaya_smoke_bob_${SUFFIX}.log" 2>/dev/null; then
	echo "bob did not finish join in time:" >&2
	cat "/tmp/pitaya_smoke_bob_${SUFFIX}.log" >&2 || true
	exit 1
fi

# Alice 注册并发送跨前端可见消息
go run ./cmd/client \
	--addr "$CONNECTOR_A" \
	--user "$ALICE" \
	--password "$PASS" \
	--register \
	--cluster \
	--send "hello $TOKEN from alice"

# 等待 bob 收到
if ! wait "$BOB_PID"; then
	echo "cross-frontend broadcast failed; bob log:" >&2
	cat "/tmp/pitaya_smoke_bob_${SUFFIX}.log" >&2 || true
	exit 1
fi
trap - EXIT

echo "cluster smoke ok (cross-frontend broadcast verified)"
