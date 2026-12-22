#!/usr/bin/env bash
# 本机 / 脚本验收 /readyz 与 /metrics。不改 compose、Dockerfile、BTA 的 /healthz 探针。
# 用法：
#   ./scripts/obs_check.sh
#   OBS_BASE=http://127.0.0.1:18081 ./scripts/obs_check.sh
#   OBS_URLS="http://127.0.0.1:18081 http://127.0.0.1:18082" ./scripts/obs_check.sh
set -euo pipefail

bases=()
if [[ -n "${OBS_URLS:-}" ]]; then
	# shellcheck disable=SC2206
	bases=($OBS_URLS)
else
	bases=("${OBS_BASE:-http://127.0.0.1:8008}")
fi

fail=0
for base in "${bases[@]}"; do
	base="${base%/}"
	echo "== obs check $base =="

	health_body="$(curl -sf "$base/healthz" || true)"
	if [[ "$health_body" != "ok" ]]; then
		echo "  /healthz want ok, got: ${health_body:-<empty>}" >&2
		fail=1
	else
		echo "  /healthz ok"
	fi

	ready_code="$(curl -s -o /tmp/pitaya_readyz_$$.json -w '%{http_code}' "$base/readyz" || true)"
	ready_body="$(cat /tmp/pitaya_readyz_$$.json 2>/dev/null || true)"
	rm -f /tmp/pitaya_readyz_$$.json
	if [[ "$ready_code" != "200" ]] || ! grep -q '"status":"ready"' <<<"$ready_body"; then
		echo "  /readyz want 200 {\"status\":\"ready\"}, got $ready_code $ready_body" >&2
		fail=1
	else
		echo "  /readyz ready"
	fi

	if [[ -z "${ADMIN_TOKEN:-}" ]]; then
		echo "  /metrics 需要 ADMIN_TOKEN（与其它管理端点相同）" >&2
		fail=1
	else
		metrics_code="$(curl -s -o /tmp/pitaya_metrics_$$.txt -w '%{http_code}' \
			-H "X-Admin-Token: $ADMIN_TOKEN" "$base/metrics" || true)"
		metrics_body="$(cat /tmp/pitaya_metrics_$$.txt 2>/dev/null || true)"
		rm -f /tmp/pitaya_metrics_$$.txt
		if [[ "$metrics_code" != "200" ]]; then
			echo "  /metrics want 200 with X-Admin-Token, got $metrics_code" >&2
			fail=1
		fi
		for name in pitaya_bind_total pitaya_join_total pitaya_rpc_errors_total; do
			if ! grep -q "$name" <<<"$metrics_body"; then
				echo "  /metrics missing $name" >&2
				fail=1
			fi
		done
		unauth_code="$(curl -s -o /dev/null -w '%{http_code}' "$base/metrics" || true)"
		if [[ "$unauth_code" != "401" ]]; then
			echo "  /metrics without token want 401, got $unauth_code" >&2
			fail=1
		fi
		if (( fail == 0 )); then
			echo "  /metrics counters present"
		fi
	fi
done

if (( fail != 0 )); then
	echo "obs check failed" >&2
	exit 1
fi
echo "obs check ok"
