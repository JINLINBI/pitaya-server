#!/usr/bin/env bash
# 脚手架自测：dry-run + 冲突拒绝 + 半截续挂 + 完整挂载，再还原挂载文件。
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

TYPE_PROBE="xzbackend"
TYPE_DOMAIN="internal/domain/${TYPE_PROBE}"
TYPE_SVC="internal/services/${TYPE_PROBE}"

GROUP_PROBE="xzgroup"
GROUP_SVC="internal/services/${GROUP_PROBE}"

cp internal/store/store.go "$BACKUP/store.go"
cp internal/bootstrap/bootstrap.go "$BACKUP/bootstrap.go"
cp cmd/server/main.go "$BACKUP/server_main.go"
cp cmd/client/main.go "$BACKUP/client_main.go"
cp internal/servertypes/types.go "$BACKUP/types.go"
cp internal/modules/extra.go "$BACKUP/extra.go"
cp -r gen/cfg "$BACKUP/gen_cfg"
cp -r data/cfg "$BACKUP/data_cfg"

LUBAN_PROBE="xz_luban"
LUBAN_DOMAIN="internal/domain/${LUBAN_PROBE}"
LUBAN_SVC="internal/services/${LUBAN_PROBE}"
# 单字母 d 曾与挂载片段里的局部变量重名。
LUBAN_GROUP="d"
LUBAN_GROUP_SVC="internal/services/${LUBAN_GROUP}"

cleanup() {
  rm -rf "$DOMAIN" "$SVC" "$TYPE_DOMAIN" "$TYPE_SVC" "$GROUP_SVC"
  rm -rf "$LUBAN_DOMAIN" "$LUBAN_SVC" "$LUBAN_GROUP_SVC"
  rm -rf internal/domain/modules internal/services/modules
  for n in disabled driver gate xzprobesvc; do
    rm -rf "internal/domain/$n" "internal/services/$n"
  done
  rm -rf gen/cfg data/cfg
  cp -r "$BACKUP/gen_cfg" gen/cfg
  cp -r "$BACKUP/data_cfg" data/cfg
  cp "$BACKUP/store.go" internal/store/store.go
  cp "$BACKUP/bootstrap.go" internal/bootstrap/bootstrap.go
  cp "$BACKUP/server_main.go" cmd/server/main.go
  cp "$BACKUP/client_main.go" cmd/client/main.go
  cp "$BACKUP/types.go" internal/servertypes/types.go
  cp "$BACKUP/extra.go" internal/modules/extra.go
  rm -rf "$BACKUP"
}
trap cleanup EXIT

chmod +x ./scripts/new-service.sh

echo "== dry-run 挂载 diff（探测名，不写盘）=="
rm -rf "$DOMAIN" "$SVC"
./scripts/new-service.sh "$PROBE" --no-wire >/tmp/new-service-no-wire.txt
grep -qx "可稍后: ./scripts/new-service.sh ${PROBE} --wire-only" /tmp/new-service-no-wire.txt
./scripts/new-service.sh "$PROBE" --wire-only --dry-run | tee /tmp/new-service-dry-run.txt
grep -q "$PASCAL" /tmp/new-service-dry-run.txt
grep -q "internal/store/store.go" /tmp/new-service-dry-run.txt
grep -q "cmd/client/main.go" /tmp/new-service-dry-run.txt

echo "== 冲突名应被拒绝 =="
for bad in mail acct config db frontend accounts app st gdb p err main cluster; do
  if ./scripts/new-service.sh "$bad" --wire-only --dry-run >/tmp/new-service-reject.txt 2>&1; then
    echo "错误: 期望拒绝 $bad，却成功了" >&2
    cat /tmp/new-service-reject.txt >&2
    exit 1
  fi
  grep -Eqi "保留名|标识冲突|冲突|关键字|遮蔽" /tmp/new-service-reject.txt
  echo "  rejected: $bad"
done

echo "== 下划线异名同包应拒绝 =="
# 注入 domain/quest_log（包名 questlog），再 wire questlog 不得被当成续挂
python3 - <<'PY'
from pathlib import Path
path = Path("internal/store/store.go")
text = path.read_text(encoding="utf-8")
inject = '\t"github.com/JINLINBI/pitaya-server/internal/domain/quest_log"\n'
marker = "\t// scaffold:domain-imports:end"
if "domain/quest_log" not in text:
    text = text.replace(marker, inject + marker, 1)
    path.write_text(text, encoding="utf-8")
PY
if python3 scripts/lib/wire_service.py dry-run --root "$ROOT" --name questlog --pkg questlog --pascal Questlog \
  >/tmp/new-service-questlog.txt 2>&1; then
  echo "错误: 期望拒绝 questlog（与 quest_log 同包），却成功了" >&2
  cat /tmp/new-service-questlog.txt >&2
  exit 1
fi
grep -Eqi "冲突|包名" /tmp/new-service-questlog.txt
cp "$BACKUP/store.go" internal/store/store.go
echo "  rejected: questlog vs quest_log"

echo "== 半截挂载可 --wire-only 续挂 =="
# 仅注入 store import，模拟中断后的半截状态；续挂须补全 bootstrap/server/client
python3 - <<'PY'
from pathlib import Path
path = Path("internal/store/store.go")
text = path.read_text(encoding="utf-8")
inject = '\t"github.com/JINLINBI/pitaya-server/internal/domain/xzprobe"\n'
marker = "\t// scaffold:domain-imports:end"
if "domain/xzprobe" not in text:
    if marker not in text:
        raise SystemExit("missing scaffold:domain-imports:end")
    text = text.replace(marker, inject + marker, 1)
    path.write_text(text, encoding="utf-8")
PY
./scripts/new-service.sh "$PROBE" --wire-only >/tmp/new-service-resume.txt
grep -q "domain/${PROBE}" internal/store/store.go
grep -q "NewService(st.${PASCAL}, cfg.Get)" internal/bootstrap/bootstrap.go
grep -q "register${PASCAL}" cmd/server/main.go
grep -q "p.ModuleOn(\"${PROBE}\")" internal/bootstrap/bootstrap.go
grep -q "Name: \"${PROBE}\"" internal/modules/extra.go
grep -q "Host: \"account\"" internal/modules/extra.go
grep -q "\"${PROBE}\"" cmd/client/main.go
echo "  resume ok"

echo "== 默认仍挂 account，不写独立 --type =="
grep -q "\"${PROBE}\"" cmd/client/main.go
if grep -q "scaffold:independent-services:begin" -A2 cmd/client/main.go | grep -q "$PROBE"; then
  echo "错误: 默认挂载不应写入 independent-services" >&2
  exit 1
fi
if grep -q "Name: \"${PROBE}\"" internal/servertypes/types.go; then
  echo "错误: 默认挂载不应登记独立 backend type" >&2
  exit 1
fi

echo "== --type room / mailbox 应拒绝 =="
for bad_type in room connector monolith mailbox; do
  rm -rf "$TYPE_DOMAIN" "$TYPE_SVC"
  if ./scripts/new-service.sh "${TYPE_PROBE}" --type "$bad_type" >/tmp/new-service-bad-type.txt 2>&1; then
    echo "错误: 期望拒绝 --type $bad_type" >&2
    cat /tmp/new-service-bad-type.txt >&2
    exit 1
  fi
  echo "  rejected --type $bad_type"
done
rm -rf "$TYPE_DOMAIN" "$TYPE_SVC"

echo "== 独立 --type 挂载（需库 backend）=="
rm -rf "$TYPE_DOMAIN" "$TYPE_SVC"
./scripts/new-service.sh "$TYPE_PROBE" --type "$TYPE_PROBE" >/tmp/new-service-typed.txt
grep -q "Name: \"${TYPE_PROBE}\"" internal/servertypes/types.go
grep -q "NeedDB: true" internal/servertypes/types.go
grep -q "if svType == \"${TYPE_PROBE}\"" cmd/server/main.go
grep -q "registerXzbackend(app, platform)" cmd/server/main.go
grep -q "Name: \"${TYPE_PROBE}\"" internal/modules/extra.go
grep -q "Host: \"${TYPE_PROBE}\"" internal/modules/extra.go
grep -q "{\"${TYPE_PROBE}\", \"${TYPE_PROBE}\"}" cmd/client/main.go
if grep -A20 "scaffold:account-services:begin" cmd/client/main.go | grep -q "\"${TYPE_PROBE}\""; then
  echo "错误: 独立 type 不应写入 accountColocated" >&2
  exit 1
fi
# 默认探测名仍在 account
grep -q "\"${PROBE}\"" cmd/client/main.go

echo "== 已挂独立 type 后不得改挂 account =="
if ./scripts/new-service.sh "$TYPE_PROBE" --wire-only >/tmp/new-service-remount.txt 2>&1; then
  echo "错误: 期望拒绝把 ${TYPE_PROBE} 从独立 type 改挂 account" >&2
  cat /tmp/new-service-remount.txt >&2
  exit 1
fi
grep -Eqi "已挂在|不能改挂|不能挂到|独立 --type" /tmp/new-service-remount.txt

echo "== handler 测试骨架已生成 =="
test -f "${SVC}/${PROBE}_handler_test.go"
grep -q "handlertest" "${SVC}/${PROBE}_handler_test.go"

echo "== --kind group 生成 Group/sticky 模板，默认不挂 account =="
rm -rf "$GROUP_SVC"
# --no-wire 打印的续挂命令须带 --kind group，并能原样执行。
./scripts/new-service.sh "$GROUP_PROBE" --kind group --type "${GROUP_PROBE}host" --no-wire >/tmp/new-service-group-hint.txt
grep -qx "可稍后: ./scripts/new-service.sh ${GROUP_PROBE} --wire-only --kind group --type ${GROUP_PROBE}host" /tmp/new-service-group-hint.txt
rm -rf "$GROUP_SVC"
./scripts/new-service.sh "$GROUP_PROBE" --kind group --no-wire >/tmp/new-service-group-hint.txt
GROUP_HINT="$(sed -n 's/^可稍后: //p' /tmp/new-service-group-hint.txt)"
[[ "$GROUP_HINT" == "./scripts/new-service.sh ${GROUP_PROBE} --wire-only --kind group --type ${GROUP_PROBE}" ]]
# shellcheck disable=SC2086
$GROUP_HINT >/tmp/new-service-group.txt
grep -q "NeedDB: false" internal/servertypes/types.go
grep -q "if svType == \"${GROUP_PROBE}\"" cmd/server/main.go
grep -q "${GROUP_PROBE}svc.AddStickyRoute" cmd/server/main.go
grep -q "${GROUP_PROBE}svc.AttachFrontendLeaveHook" cmd/server/main.go
grep -q "Name: \"${GROUP_PROBE}\"" internal/modules/extra.go
grep -q "Host: \"${GROUP_PROBE}\"" internal/modules/extra.go
grep -q "platform.ModuleOn(\"${GROUP_PROBE}\")" cmd/server/main.go
if grep -A20 "scaffold:account-services:begin" cmd/client/main.go | grep -q "\"${GROUP_PROBE}\""; then
  echo "错误: group 模板不应写入 accountColocated" >&2
  exit 1
fi
if [[ -d "internal/domain/${GROUP_PROBE}" ]]; then
  echo "错误: group 模板不应生成 domain 目录" >&2
  exit 1
fi
# 默认探测名仍挂 account
grep -q "\"${PROBE}\"" cmd/client/main.go

echo "== 默认脚手架不生成 Luban 表 =="
diff -r "$BACKUP/gen_cfg" gen/cfg
diff -r "$BACKUP/data_cfg" data/cfg

echo "== 挂载冲突在写盘前拒绝 =="
for flags in "" "--luban" "--kind group --luban" "--no-wire --luban" "--dry-run"; do
  # shellcheck disable=SC2086
  if ./scripts/new-service.sh modules $flags >/tmp/new-service-precheck.txt 2>&1; then
    echo "错误: 期望拒绝 modules $flags" >&2
    exit 1
  fi
  grep -q "标识冲突" /tmp/new-service-precheck.txt
  test ! -e internal/domain/modules
  test ! -e internal/services/modules
  diff -r "$BACKUP/gen_cfg" gen/cfg
  diff -r "$BACKUP/data_cfg" data/cfg
done

echo "== --luban 生成并接入 Luban 表 =="
if ./scripts/new-service.sh item --luban --no-wire >/tmp/new-service-luban-conflict.txt 2>&1; then
  echo "错误: 期望拒绝与 TbItem 冲突的 Luban 表" >&2
  exit 1
fi
grep -q "Luban 表冲突" /tmp/new-service-luban-conflict.txt
test ! -e internal/domain/item
make -s new-service NAME="$LUBAN_PROBE" LUBAN=1 >/tmp/new-service-luban.txt
test -f gen/cfg/TbXzLuban.go
test -f data/cfg/tbxzluban.json
grep -q "TbXzLuban" gen/cfg/Tables.go
grep -Eq '"tbxzluban": +"'"${LUBAN_PROBE}"'"' gen/cfg/load.go
grep -q "t.TbXzLuban" "${LUBAN_DOMAIN}/table.go"
./scripts/new-service.sh "$LUBAN_GROUP" --kind group --luban --no-wire >/dev/null
./scripts/new-service.sh "$LUBAN_GROUP" --kind group --wire-only >/dev/null
grep -q "h := dsvc.New(groupDeps)" cmd/server/main.go
grep -q "groupDeps.Cfg = platform.Cfg.Get" cmd/server/main.go
if ./scripts/new-service.sh "$LUBAN_PROBE" --luban --wire-only >/dev/null 2>&1; then
  echo "错误: 期望拒绝 --luban --wire-only" >&2
  exit 1
fi
go test ./gen/cfg/ "./${LUBAN_DOMAIN}/" "./${LUBAN_SVC}/" "./${LUBAN_GROUP_SVC}/"
go test ./internal/platform/cfg/ ./internal/domain/... ./internal/services/inventory/ ./internal/services/mailbox/ ./internal/services/shop/

echo "== 与挂载点局部变量同名的服务用 import 别名挂载 =="
./scripts/new-service.sh disabled >/dev/null
./scripts/new-service.sh driver --type driver >/dev/null
./scripts/new-service.sh gate --kind group >/dev/null
grep -q 'disabledsvc "github.com/JINLINBI/pitaya-server/internal/domain/disabled"' internal/bootstrap/bootstrap.go
grep -q 'driversvc "github.com/JINLINBI/pitaya-server/internal/domain/driver"' internal/store/store.go
grep -q 'gatesvc "github.com/JINLINBI/pitaya-server/internal/services/gate"' cmd/server/main.go
go build ./internal/store/ ./internal/bootstrap/ ./cmd/server/

echo "== 重复 --wire-only 不改动挂载文件 =="
MOUNTS=(internal/store/store.go internal/bootstrap/bootstrap.go cmd/server/main.go cmd/client/main.go internal/servertypes/types.go internal/modules/extra.go)
before="$(cat "${MOUNTS[@]}" | cksum)"
./scripts/new-service.sh "$PROBE" --wire-only >/tmp/new-service-rewire.txt
./scripts/new-service.sh "$TYPE_PROBE" --type "$TYPE_PROBE" --wire-only >>/tmp/new-service-rewire.txt
./scripts/new-service.sh "$GROUP_PROBE" --kind group --wire-only >>/tmp/new-service-rewire.txt
./scripts/new-service.sh "$LUBAN_GROUP" --kind group --wire-only >>/tmp/new-service-rewire.txt
./scripts/new-service.sh "$LUBAN_PROBE" --wire-only >>/tmp/new-service-rewire.txt
if [[ "$(cat "${MOUNTS[@]}" | cksum)" != "$before" ]]; then
  echo "错误: 重复 --wire-only 改动了挂载文件" >&2
  cat /tmp/new-service-rewire.txt >&2
  exit 1
fi

echo "== 服务名与已挂载服务的 import 别名同名 =="
./scripts/new-service.sh xzprobesvc >/dev/null
grep -q "${PROBE}svcsvc \"github.com/JINLINBI/pitaya-server/internal/domain/${PROBE}svc\"" internal/store/store.go
go test "./internal/services/${PROBE}svc/"

echo "== group 模板成员与会话回归 =="
cp scripts/testdata/group_regression_test.go "${GROUP_SVC}/group_regression_test.go"

echo "== go test/build =="
go test "./internal/domain/${PROBE}/" "./internal/services/${PROBE}/"
go test "./internal/domain/${TYPE_PROBE}/" "./internal/services/${TYPE_PROBE}/"
go test "./internal/services/${GROUP_PROBE}/"
go test ./internal/store/ ./internal/bootstrap/ ./internal/servertypes/ ./internal/modules/ ./internal/platform/env/ ./internal/health/ ./cmd/client/ ./cmd/server/
go build -o /tmp/pitaya-server-scaffold-probe ./cmd/server
go build -o /tmp/pitaya-client-scaffold-probe ./cmd/client

echo "OK: new-service scaffold apply 自测通过"
