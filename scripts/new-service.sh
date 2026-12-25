#!/usr/bin/env bash
# 生成业务服务 domain + services 骨架，并自动挂载 store / bootstrap / cmd。
# 用法:
#   ./scripts/new-service.sh <name>
#   ./scripts/new-service.sh <name> --dry-run     # 只打印挂载 diff，不写盘（仍生成骨架除非配合 --wire-only）
#   ./scripts/new-service.sh <name> --no-wire     # 只生成骨架，不改挂载文件
#   ./scripts/new-service.sh <name> --wire-only   # 只挂载（骨架须已存在）
#   ./scripts/new-service.sh <name> --type quest  # 挂到独立 backend --type（需库）
#   ./scripts/new-service.sh <name> --kind group  # room 风格 Group / sticky 模板（不连库）
#   make new-service NAME=<name>
#   make new-service NAME=<name> TYPE=<backend>
#   make new-service NAME=<name> KIND=group
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
WIRE_PY="$ROOT/scripts/lib/wire_service.py"

NAME=""
DRY_RUN=0
NO_WIRE=0
WIRE_ONLY=0
BACKEND_TYPE="account"
KIND="db"

usage() {
  cat >&2 <<'EOF'
用法: scripts/new-service.sh <name> [--type <backend>] [--kind db|group] [--dry-run] [--no-wire] [--wire-only]
  name: 小写蛇形或单词，如 inventory / quest_log（仅 [a-z][a-z0-9_]*）

默认 --kind db 生成:
  internal/domain/<name>/{model,repository,service,service_test}.go
  internal/services/<name>/{deps,<name>,<name>_handler_test}.go
并自动挂载（写入）:
  internal/store/store.go
  internal/bootstrap/bootstrap.go
  cmd/server/main.go（monolith + account；--type 时改挂独立 backend）
  cmd/client/main.go（默认 account 同进程前缀；--type 时写独立前缀）
  internal/modules/extra.go（登记可开关模块，缺省开启）

--kind group 生成无库 Group / sticky 骨架（对照 room），默认独立 --type=<name>，NeedDB=false。
默认 make new-service 仍把需库业务挂在 account。

标志:
  --type NAME  挂到独立集群 backend --type（db 默认需库；group 默认 NeedDB=false）
               db 省略或 --type account 时仍与 account 同进程
  --kind db|group  默认 db；group 为 room 风格模板
  --dry-run    打印挂载 unified diff，不写挂载文件；仍生成骨架（除非 --wire-only）
  --no-wire    只生成骨架，不挂载
  --wire-only  只跑挂载（db 要求 domain/services；group 要求 services 目录已存在）
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help) usage; exit 1 ;;
    --dry-run) DRY_RUN=1; shift ;;
    --no-wire) NO_WIRE=1; shift ;;
    --wire-only) WIRE_ONLY=1; shift ;;
    --type)
      if [[ $# -lt 2 ]]; then
        echo "错误: --type 需要参数" >&2
        usage
        exit 1
      fi
      BACKEND_TYPE="$2"
      shift 2
      ;;
    --kind)
      if [[ $# -lt 2 ]]; then
        echo "错误: --kind 需要参数" >&2
        usage
        exit 1
      fi
      KIND="$(tr '[:upper:]' '[:lower:]' <<<"$2")"
      shift 2
      ;;
    -*)
      echo "错误: 未知参数 $1" >&2
      usage
      exit 1
      ;;
    *)
      if [[ -n "$NAME" ]]; then
        echo "错误: 多余参数 $1" >&2
        usage
        exit 1
      fi
      NAME="$1"
      shift
      ;;
  esac
done

if [[ -z "$NAME" ]]; then
  usage
  exit 1
fi

if [[ "$NO_WIRE" -eq 1 && "$WIRE_ONLY" -eq 1 ]]; then
  echo "错误: --no-wire 与 --wire-only 互斥" >&2
  exit 1
fi

if [[ ! "$NAME" =~ ^[a-z][a-z0-9_]*$ ]]; then
  echo "错误: name 须匹配 ^[a-z][a-z0-9_]*$ ，收到: $NAME" >&2
  exit 1
fi

BACKEND_TYPE="$(tr '[:upper:]' '[:lower:]' <<<"$BACKEND_TYPE")"
if [[ ! "$BACKEND_TYPE" =~ ^[a-z][a-z0-9_]*$ ]]; then
  echo "错误: --type 须匹配 ^[a-z][a-z0-9_]*$ ，收到: $BACKEND_TYPE" >&2
  exit 1
fi
case "$KIND" in
  db|group) ;;
  *)
    echo "错误: --kind 须为 db 或 group，收到: $KIND" >&2
    exit 1
    ;;
esac

if [[ "$KIND" == "group" && "$BACKEND_TYPE" == "account" ]]; then
  BACKEND_TYPE="$NAME"
fi

case "$BACKEND_TYPE" in
  account) ;;
  connector|room|monolith|standalone|frontend)
    echo "错误: --type $BACKEND_TYPE 为内置进程角色，不能作为独立业务 backend" >&2
    exit 1
    ;;
esac

if [[ "$KIND" == "group" && "$BACKEND_TYPE" == "account" ]]; then
  echo "错误: --kind group 不能挂到 account，请使用独立 --type" >&2
  exit 1
fi

# Go 包名：去掉下划线（inventory_bag → inventorybag）
PKG="${NAME//_/}"
# 导出类型前缀：蛇形转 Pascal（quest_log → QuestLog）
to_pascal() {
  local s="$1" out="" part
  IFS='_' read -ra parts <<<"$s"
  for part in "${parts[@]}"; do
    out+="$(tr '[:lower:]' '[:upper:]' <<<"${part:0:1}")${part:1}"
  done
  printf '%s' "$out"
}
PASCAL="$(to_pascal "$NAME")"

# 保留名：已有进程类型 / 金样 / import / 挂载局部变量（app/st/gdb/p…）/ 常见 Go 关键字
case "$NAME" in
  account|accounts|acct|connector|conn|room|mailbox|mail|friends|friend|shop|roominvite|monolith|standalone| \
  frontend|config|cfg|db|store|bootstrap|health|auth|env|sessionx|serverwire|pitayalog| \
  component|acceptor|pitaya|gencfg|flag|log|fmt|strings|context|json|os|time| \
  app|builder|cluster|err|gdb|hs|jwt|main|mode|p|platform|port|settings|sid|st|sv|svtype| \
  any|bool|byte|chan|const|error|false|func|go|import|int|interface|len|make|map|new|nil| \
  package|range|return|string|struct|true|type|var)
    echo "错误: '$NAME' 为保留名（已有服务、--type、挂载局部名或 Go 关键字），请换名" >&2
    exit 1
    ;;
esac

DOMAIN_DIR="$ROOT/internal/domain/$NAME"
SVC_DIR="$ROOT/internal/services/$NAME"

generate_stubs() {
  if [[ -e "$DOMAIN_DIR" || -e "$SVC_DIR" ]]; then
    echo "错误: 已存在 $DOMAIN_DIR 或 $SVC_DIR，拒绝覆盖" >&2
    exit 1
  fi

  mkdir -p "$DOMAIN_DIR" "$SVC_DIR"

  cat >"$DOMAIN_DIR/model.go" <<EOF
package $PKG

import "time"

// Item ${PASCAL} 示例实体（按需改名与字段）。
type Item struct {
	ID        uint64    \`gorm:"primaryKey;autoIncrement"\`
	PlayerID  string    \`gorm:"index;size:64;not null"\`
	CreatedAt time.Time \`gorm:"autoCreateTime"\`
}

// TableName GORM 表名。
func (Item) TableName() string { return "${NAME}_items" }
EOF

  cat >"$DOMAIN_DIR/repository.go" <<EOF
package $PKG

import (
	"context"

	"gorm.io/gorm"
)

// Repository ${PASCAL} 持久化。
type Repository struct {
	db *gorm.DB
}

// NewRepository 创建仓储。
func NewRepository(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Create 写入一条记录。
func (r *Repository) Create(ctx context.Context, m *Item) error {
	return r.db.WithContext(ctx).Create(m).Error
}

// ListByPlayer 按玩家列出。
func (r *Repository) ListByPlayer(ctx context.Context, playerID string, limit int) ([]Item, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []Item
	err := r.db.WithContext(ctx).
		Where("player_id = ?", playerID).
		Order("id desc").
		Limit(limit).
		Find(&rows).Error
	return rows, err
}
EOF

  cat >"$DOMAIN_DIR/service.go" <<EOF
package $PKG

import (
	"context"
	"errors"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
)

var (
	ErrEmptyPlayer = errors.New("player_id required")
)

// Service ${PASCAL} 用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo *Repository
	cfg  func() *gencfg.Tables
}

// NewService 创建领域服务；cfg 可为 nil（用内置默认；限额类规则对照 friends/mailbox）。
func NewService(repo *Repository, cfg func() *gencfg.Tables) *Service {
	return &Service{repo: repo, cfg: cfg}
}

func (s *Service) global() *gencfg.GlobalConfig {
	if s.cfg == nil {
		return nil
	}
	t := s.cfg()
	if t == nil {
		return nil
	}
	return t.TbGlobalConfig
}

// Ping 占位用例：校验 playerID 非空。实现业务时替换，并按需读 s.global()。
func (s *Service) Ping(_ context.Context, playerID string) error {
	if strings.TrimSpace(playerID) == "" {
		return ErrEmptyPlayer
	}
	return nil
}
EOF

  cat >"$DOMAIN_DIR/service_test.go" <<EOF
package $PKG

import (
	"context"
	"errors"
	"testing"
)

func TestServicePing(t *testing.T) {
	t.Parallel()
	svc := NewService(nil, nil)
	if err := svc.Ping(context.Background(), "p1"); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := svc.Ping(context.Background(), "  "); !errors.Is(err, ErrEmptyPlayer) {
		t.Fatalf("err = %v, want ErrEmptyPlayer", err)
	}
}
EOF

  cat >"$SVC_DIR/deps.go" <<EOF
package $PKG

import domain "github.com/JINLINBI/pitaya-server/internal/domain/$NAME"

// Deps ${PASCAL} Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	${PASCAL} *domain.Service
}
EOF

  cat >"$SVC_DIR/${NAME}_handler_test.go" <<EOF
package $PKG

import (
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/$NAME"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
)

// 对照 mailbox_handler_test.go：handler 集成测不启完整 Pitaya，只注入会话 ctx。
func Test${PASCAL}HandlerPingRequiresBind(t *testing.T) {
	h := New(Deps{${PASCAL}: domain.NewService(nil, nil)})
	resp, err := h.Ping(handlertest.Unbound())
	if err != nil || resp == nil || resp.Code != 401 {
		t.Fatalf("unbound ping: resp=%+v err=%v", resp, err)
	}
	resp, err = h.Ping(handlertest.Bound("player-1"))
	if err != nil || resp == nil || resp.Code != 200 {
		t.Fatalf("bound ping: resp=%+v err=%v", resp, err)
	}
}
EOF

  cat >"$SVC_DIR/${NAME}.go" <<EOF
package $PKG

import (
	"context"
	"errors"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/$NAME"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// PingResp 占位响应。
type PingResp struct {
	Code int    \`json:"code"\`
	Msg  string \`json:"msg"\`
}

// Handler ${PASCAL} Pitaya 组件（薄适配层）。
type Handler struct {
	component.Base
	svc *domain.Service
}

// New 创建 Handler（无状态转发类服务不强制持有 pitaya.Pitaya；需要 Group/RPC 时自行注入）。
func New(d Deps) *Handler {
	return &Handler{svc: d.${PASCAL}}
}

// Ping 需已 Bind 的会话；占位路由 ${NAME}.ping。
func (h *Handler) Ping(ctx context.Context) (*PingResp, error) {
	if h.svc == nil {
		return nil, pitaya.Error(errors.New("${NAME} unavailable"), "CN-${PASCAL}", nil)
	}
	uid, err := sessionx.RequireUID(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &PingResp{Code: code, Msg: msg}, nil
	}
	if err := h.svc.Ping(ctx, uid); err != nil {
		return &PingResp{Code: 400, Msg: err.Error()}, nil
	}
	return &PingResp{Code: 200, Msg: "ok"}, nil
}
EOF

  echo "已生成:"
  echo "  $DOMAIN_DIR/"
  echo "  $SVC_DIR/"
}

generate_group_stubs() {
  if [[ -e "$DOMAIN_DIR" || -e "$SVC_DIR" ]]; then
    echo "错误: 已存在 $DOMAIN_DIR 或 $SVC_DIR，拒绝覆盖" >&2
    exit 1
  fi
  mkdir -p "$SVC_DIR"

  cat >"$SVC_DIR/deps.go" <<EOF
package $PKG

import pitaya "github.com/topfreegames/pitaya/v3/pkg"

// Deps ${PASCAL} Pitaya 组件依赖（不依赖 bootstrap；无库）。
type Deps struct {
	App          pitaya.Pitaya
	FrontendType string
}
EOF

  cat >"$SVC_DIR/route.go" <<EOF
package $PKG

import (
	"context"
	"encoding/json"
	"fmt"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/route"
)

// SessionGroupID 前端会话上记录成员所在 group（断线退组用）。
const SessionGroupID = "${NAME}_group_id"

type stickyPayload struct {
	ServerID string \`json:"serverId"\`
}

// ExtractServerID 从 JSON payload 取出 serverId。
func ExtractServerID(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	var p stickyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return ""
	}
	return p.ServerID
}

// AddStickyRoute 在 frontend 上注册粘性路由：payload 带 serverId 时打到该副本。
func AddStickyRoute(app pitaya.Pitaya) error {
	if app == nil {
		return fmt.Errorf("${NAME}: nil app")
	}
	return app.AddRoute("${BACKEND_TYPE}", func(
		_ context.Context,
		_ *route.Route,
		payload []byte,
		servers map[string]*cluster.Server,
	) (*cluster.Server, error) {
		if sid := ExtractServerID(payload); sid != "" {
			sv, ok := servers[sid]
			if !ok {
				return nil, fmt.Errorf("${NAME} server %q not in service discovery", sid)
			}
			return sv, nil
		}
		for _, sv := range servers {
			return sv, nil
		}
		return nil, fmt.Errorf("no ${NAME} servers available")
	})
}
EOF

  cat >"$SVC_DIR/leave.go" <<EOF
package $PKG

import (
	"context"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// AttachFrontendLeaveHook 在 frontend SessionPool 上退组。
// 集群 backend 不能 session.OnClose，成员清理必须在 connector 完成。
func AttachFrontendLeaveHook(pool session.SessionPool, appPtr *pitaya.Pitaya) {
	if pool == nil || appPtr == nil {
		return
	}
	pool.OnSessionClose(func(s session.Session) {
		if s == nil {
			return
		}
		uid := s.UID()
		if uid == "" {
			return
		}
		app := *appPtr
		if app == nil {
			return
		}
		group := GroupName
		if v := s.Get(SessionGroupID); v != nil {
			if g, ok := v.(string); ok && g != "" {
				group = g
			}
		}
		_ = app.GroupRemoveMember(context.Background(), group, uid)
	})
}
EOF

  cat >"$SVC_DIR/${NAME}.go" <<EOF
package $PKG

import (
	"context"

	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// GroupName 本服务默认群组（集群需 etcd Groups）。
const GroupName = "${NAME}"

// JoinResponse 进组结果。
type JoinResponse struct {
	Code     int    \`json:"code"\`
	Result   string \`json:"result"\`
	ServerID string \`json:"serverId,omitempty"\`
}

// Handler ${PASCAL} Pitaya 组件（room 风格 Group / sticky 薄适配）。
type Handler struct {
	component.Base
	app          pitaya.Pitaya
	frontendType string
}

// New 创建 Handler。
func New(d Deps) *Handler {
	ft := d.FrontendType
	if ft == "" {
		ft = "connector"
	}
	return &Handler{app: d.App, frontendType: ft}
}

// Init 创建默认 group。
func (h *Handler) Init() {
	if h.app != nil {
		_ = h.app.GroupCreate(context.Background(), GroupName)
	}
}

// Join 加入默认 group；返回本进程 serverId 供后续 sticky 请求。
func (h *Handler) Join(ctx context.Context) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &JoinResponse{Code: code, Result: msg}, nil
	}
	if h.app == nil {
		return &JoinResponse{Code: 500, Result: "unavailable"}, nil
	}
	uid := s.UID()
	if err := h.app.GroupAddMember(ctx, GroupName, uid); err != nil {
		return nil, err
	}
	_ = s.Set(SessionGroupID, GroupName)
	if err := s.OnClose(func() {
		_ = h.app.GroupRemoveMember(context.Background(), GroupName, uid)
	}); err != nil {
		_ = err
	}
	return &JoinResponse{Code: 200, Result: "success", ServerID: h.app.GetServerID()}, nil
}

// Leave 离开默认 group。
func (h *Handler) Leave(ctx context.Context) (*JoinResponse, error) {
	s, err := sessionx.RequireSession(ctx)
	if err != nil {
		code, msg := sessionx.AuthReject(err)
		return &JoinResponse{Code: code, Result: msg}, nil
	}
	if h.app != nil {
		_ = h.app.GroupRemoveMember(ctx, GroupName, s.UID())
	}
	_ = s.Remove(SessionGroupID)
	return &JoinResponse{Code: 200, Result: "success"}, nil
}
EOF

  cat >"$SVC_DIR/${NAME}_handler_test.go" <<EOF
package $PKG

import (
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
)

func Test${PASCAL}HandlerJoinRequiresBind(t *testing.T) {
	h := New(Deps{})
	resp, err := h.Join(handlertest.Unbound())
	if err != nil || resp == nil || resp.Code != 401 {
		t.Fatalf("unbound join: resp=%+v err=%v", resp, err)
	}
}

func TestExtractServerID(t *testing.T) {
	if got := ExtractServerID([]byte(\`{"serverId":"arena-1"}\`)); got != "arena-1" {
		t.Fatalf("ExtractServerID=%q", got)
	}
}
EOF

  echo "已生成:"
  echo "  $SVC_DIR/"
}

run_wire() {
  local mode="$1"
  if [[ ! -f "$WIRE_PY" ]]; then
    echo "错误: 缺少 $WIRE_PY" >&2
    exit 1
  fi
  python3 "$WIRE_PY" "$mode" --root "$ROOT" --name "$NAME" --pkg "$PKG" --pascal "$PASCAL" --backend-type "$BACKEND_TYPE" --kind "$KIND"
}

if [[ "$WIRE_ONLY" -eq 1 ]]; then
  if [[ "$KIND" == "group" ]]; then
    if [[ ! -d "$SVC_DIR" ]]; then
      echo "错误: --wire-only --kind group 需要已存在 $SVC_DIR" >&2
      exit 1
    fi
  elif [[ ! -d "$DOMAIN_DIR" || ! -d "$SVC_DIR" ]]; then
    echo "错误: --wire-only 需要已存在 $DOMAIN_DIR 与 $SVC_DIR" >&2
    exit 1
  fi
else
  if [[ "$KIND" == "group" ]]; then
    generate_group_stubs
  else
    generate_stubs
  fi
fi

if [[ "$NO_WIRE" -eq 1 ]]; then
  WIRE_HINT="./scripts/new-service.sh ${NAME} --wire-only"
  if [[ "$BACKEND_TYPE" != "account" ]]; then
    WIRE_HINT="${WIRE_HINT} --type ${BACKEND_TYPE}"
  fi
  cat <<EOF

── 未挂载（--no-wire）──────────────────────────────────────
可稍后: ${WIRE_HINT}
或对照 docs/adding-a-service.md 手工改 scaffold:* 标记块。
EOF
  exit 0
fi

echo
if [[ "$DRY_RUN" -eq 1 ]]; then
  echo "── 挂载 dry-run（不写盘）──────────────────────────────"
  run_wire dry-run
else
  echo "── 自动挂载──────────────────────────────────────────"
  run_wire apply
fi

cat <<EOF

── 下一步──────────────────────────────────────────────────
[ ] 填 domain 业务（限额读 s.global() / TbGlobalConfig，见 friends、mailbox）
[ ] go test ./internal/domain/${NAME}/ ./internal/services/${NAME}/
[ ] go test ./...
[ ] 单体路由: ${NAME}.ping ；集群 CLI: ${BACKEND_TYPE}.${NAME}.ping（已写入 client 前缀表）
[ ] 集群进程: go run ./cmd/server --type ${BACKEND_TYPE}
[ ] 对照 docs/adding-a-service.md

会话鉴权: handler 内使用 sessionx.RequireUID（已写入 stub）。
EOF
