#!/usr/bin/env bash
# SQLite 恢复。先停止写该库的进程（单体或 account）。
# restore 会在覆盖前删除目标旁的 -wal / -shm / -journal。
# 用法: ./scripts/sqlite_restore.sh <backup> [dst]
# FORCE=1 时覆盖已存在目标。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
if [[ $# -lt 1 ]]; then
  echo "用法: $0 <backup.db> [dst]" >&2
  exit 2
fi
SRC="$1"
DST="${2:-${DATABASE_DSN:-pitaya.db}}"
cd "$ROOT"
args=(restore --src "$SRC" --dst "$DST")
if [[ "${FORCE:-}" == "1" ]]; then
  args+=(--force)
fi
go run ./cmd/sqlitebak "${args[@]}"
