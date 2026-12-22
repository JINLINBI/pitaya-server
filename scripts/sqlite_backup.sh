#!/usr/bin/env bash
# SQLite 在线备份（VACUUM INTO）。源库可仍被进程打开。
# 用法: ./scripts/sqlite_backup.sh [src] [dst]
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
SRC="${1:-${DATABASE_DSN:-pitaya.db}}"
DST="${2:-pitaya-$(date -u +%Y%m%dT%H%M%SZ).bak.db}"
cd "$ROOT"
go run ./cmd/sqlitebak backup --src "$SRC" --dst "$DST"
