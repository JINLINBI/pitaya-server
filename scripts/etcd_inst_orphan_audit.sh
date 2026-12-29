#!/usr/bin/env bash
# 审计（并可选删除）无目录、无 group 索引的 inst:* etcd Group（升级前残留）。
# 默认 dry-run。需要 etcdctl v3（ETCDCTL_API=3；键存在性用 get --keys-only，不用 --count-only）。
#
#   PITAYA_ETCD_ENDPOINTS=127.0.0.1:2379 ./scripts/etcd_inst_orphan_audit.sh
#   PITAYA_ETCD_ENDPOINTS=127.0.0.1:2379 ./scripts/etcd_inst_orphan_audit.sh --apply
#
set -euo pipefail

endpoints="${PITAYA_ETCD_ENDPOINTS:-127.0.0.1:2379}"
groups_prefix="${PITAYA_GROUPS_PREFIX:-pitaya/}"
loc_prefix="${PITAYA_ROOM_LOC_PREFIX:-pitaya/room/loc/}"
index_prefix="${PITAYA_ROOM_GROUP_INDEX_PREFIX:-pitaya/room/group/}"

apply=0
for arg in "$@"; do
	case "$arg" in
	--apply) apply=1 ;;
	-h | --help)
		echo "用法: $0 [--apply]" >&2
		echo "  --apply  删除审计到的候选键（交互确认）" >&2
		exit 0
		;;
	*)
		echo "未知参数: $arg" >&2
		exit 2
		;;
	esac
done

if ! command -v etcdctl >/dev/null 2>&1; then
	echo "需要 etcdctl（etcd v3）" >&2
	exit 1
fi

export ETCDCTL_API=3
etcd=(etcdctl --endpoints="$endpoints")

# etcd_key_present 在键存在时返回 0；键不存在返回 1。etcd 不可达时终止脚本。
etcd_key_present() {
	local key="$1"
	local out code
	set +e
	out=$("${etcd[@]}" get "$key" --keys-only 2>&1)
	code=$?
	set -e
	if [[ $code -ne 0 ]]; then
		echo "etcd get failed for $key: $out" >&2
		exit 1
	fi
	[[ -n "$out" ]]
}

group_root="${groups_prefix}groups/inst:"
echo "== inst group orphan audit =="
echo "endpoints=$endpoints"
echo "group_root=$group_root"
echo "mode=$([[ $apply -eq 1 ]] && echo apply || echo dry-run)"
echo

mapfile -t group_keys < <("${etcd[@]}" get "$group_root" --prefix --keys-only 2>/dev/null | LC_ALL=C sort -u || true)
declare -A seen_room=()
candidates=()

for key in "${group_keys[@]}"; do
	[[ -z "$key" ]] && continue
	# 只处理 group 根键 inst:{roomId}，跳过 .../uids/...
	if [[ "$key" == */uids/* ]] || [[ "$key" == */uids ]]; then
		continue
	fi
	rel="${key#"$group_root"}"
	if [[ "$rel" == */* ]]; then
		continue
	fi
	room_id="$rel"
	if [[ -z "$room_id" ]] || [[ "$room_id" == *"/"* ]]; then
		continue
	fi
	if [[ -n "${seen_room[$room_id]:-}" ]]; then
		continue
	fi
	seen_room[$room_id]=1

	loc_key="${loc_prefix}${room_id}"
	index_key="${index_prefix}${room_id}"

	if etcd_key_present "$loc_key"; then
		continue
	fi
	if etcd_key_present "$index_key"; then
		continue
	fi
	candidates+=("$room_id")
	echo "candidate roomId=$room_id group_key=$key"
done

echo
echo "candidates: ${#candidates[@]}"
if [[ ${#candidates[@]} -eq 0 ]]; then
	echo "nothing to do"
	exit 0
fi

if [[ $apply -eq 0 ]]; then
	echo "dry-run only; re-run with --apply to delete (see docs/instance-room-ops.md)"
	exit 0
fi

echo "即将删除 ${#candidates[@]} 个无索引、无目录的 inst Group（含成员子键）。"
read -r -p "输入 APPLY 继续: " confirm
if [[ "$confirm" != "APPLY" ]]; then
	echo "aborted"
	exit 1
fi

for room_id in "${candidates[@]}"; do
	gprefix="${group_root}${room_id}"
	echo "deleting $gprefix ..."
	"${etcd[@]}" del "${gprefix}/uids/" --prefix >/dev/null || true
	"${etcd[@]}" del "$gprefix" >/dev/null || true
done
echo "done"