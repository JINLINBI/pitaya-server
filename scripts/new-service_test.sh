#!/usr/bin/env bash
# 脚手架自测：dry-run + 真实挂载探测名，再还原挂载文件与探测目录。
# 用法（仓库根）: ./scripts/new-service_test.sh
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

PROBE="xzprobe"
# 与 new-service.sh to_pascal 一致（单词 → 首字母大写）
PASCAL="$(tr '[:lower:]' '[:upper:]' <<<"${PROBE:0:1}")${PROBE:1}"
DOMAIN="internal/domain/${PROBE}"
SVC="internal/services/${PROBE}"
BACKUP="$(mktemp -d)"

cp internal/store/store.go "$BACKUP/store.go"
cp internal/bootstrap/bootstrap.go "$BACKUP/bootstrap.go"
cp cmd/server/main.go "$BACKUP/server_main.go"
cp cmd/client/main.go "$BACKUP/client_main.go"

cleanup() {
  rm -rf "$DOMAIN" "$SVC"
  cp "$BACKUP/store.go" internal/store/store.go
  cp "$BACKUP/bootstrap.go" internal/bootstrap/bootstrap.go
  cp "$BACKUP/server_main.go" cmd/server/main.go
  cp "$BACKUP/client_main.go" cmd/client/main.go
  rm -rf "$BACKUP"
}
trap cleanup EXIT

chmod +x ./scripts/new-service.sh

echo "== dry-run 挂载 diff（探测名，不写盘）=="
rm -rf "$DOMAIN" "$SVC"
./scripts/new-service.sh "$PROBE" --no-wire >/dev/null
./scripts/new-service.sh "$PROBE" --wire-only --dry-run | tee /tmp/new-service-dry-run.txt
grep -q "$PASCAL" /tmp/new-service-dry-run.txt
grep -q "internal/store/store.go" /tmp/new-service-dry-run.txt
grep -q "cmd/client/main.go" /tmp/new-service-dry-run.txt

echo "== apply 挂载 + go test/build =="
./scripts/new-service.sh "$PROBE" --wire-only
go test "./internal/domain/${PROBE}/" "./internal/services/${PROBE}/"
go test ./internal/store/ ./internal/bootstrap/
go build -o /tmp/pitaya-server-scaffold-probe ./cmd/server
go build -o /tmp/pitaya-client-scaffold-probe ./cmd/client

grep -q "domain/${PROBE}" internal/store/store.go
grep -q "NewService(st.${PASCAL}, cfg.Get)" internal/bootstrap/bootstrap.go
grep -q "register${PASCAL}" cmd/server/main.go
grep -q "\"${PROBE}\"" cmd/client/main.go

echo "== 冲突名应被拒绝 =="
for bad in mail acct config db frontend accounts; do
  if ./scripts/new-service.sh "$bad" --wire-only --dry-run >/tmp/new-service-reject.txt 2>&1; then
    echo "错误: 期望拒绝 $bad，却成功了" >&2
    cat /tmp/new-service-reject.txt >&2
    exit 1
  fi
  grep -Eqi "保留名|标识冲突|冲突" /tmp/new-service-reject.txt
  echo "  rejected: $bad"
done

echo "OK: new-service scaffold apply 自测通过"
