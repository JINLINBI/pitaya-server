#!/usr/bin/env bash
# 生成业务服务 domain + services 骨架，并打印手工挂载清单。
# 用法: ./scripts/new-service.sh <name>
#   或: make new-service NAME=<name>
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
NAME="${1:-}"

usage() {
  cat >&2 <<'EOF'
用法: scripts/new-service.sh <name>
  name: 小写蛇形或单词，如 inventory / quest_log（仅 [a-z][a-z0-9_]*）

生成:
  internal/domain/<name>/{model,repository,service,service_test}.go
  internal/services/<name>/{deps,<name>}.go

不自动改 bootstrap / store.Models / cmd/server；见脚本末尾清单。
EOF
}

if [[ -z "$NAME" || "$NAME" == "-h" || "$NAME" == "--help" ]]; then
  usage
  exit 1
fi

if [[ ! "$NAME" =~ ^[a-z][a-z0-9_]*$ ]]; then
  echo "错误: name 须匹配 ^[a-z][a-z0-9_]*$ ，收到: $NAME" >&2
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

DOMAIN_DIR="$ROOT/internal/domain/$NAME"
SVC_DIR="$ROOT/internal/services/$NAME"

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
)

var (
	ErrEmptyPlayer = errors.New("player_id required")
)

// Service ${PASCAL} 用例（纯领域，不依赖 Pitaya）。
type Service struct {
	repo *Repository
}

// NewService 创建领域服务。
func NewService(repo *Repository) *Service {
	return &Service{repo: repo}
}

// Ping 占位用例：校验 playerID 非空。实现业务时替换。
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
	svc := NewService(nil)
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
		return &PingResp{Code: 401, Msg: "not logged in"}, nil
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
echo
cat <<EOF
── 手工挂载清单（脚本不改这些文件）────────────────────────
[ ] 1. internal/store/store.go
      - Models() 追加 &${PKG}.Item{}（或你的实体）
      - Store 增加仓储字段并在 fromDB 里 NewRepository
[ ] 2. internal/bootstrap/bootstrap.go
      - Platform 增加字段: ${PASCAL} *${PKG}.Service
      - NeedDB 分支: 用 store 仓储 NewService 赋给 Platform
[ ] 3. cmd/server/main.go
      - register${PASCAL}(app, platform)
      - monolith / account（或新 --type）里调用注册
      - 示例:
          h := ${PKG}.New(${PKG}.Deps{${PASCAL}: platform.${PASCAL}})
          app.Register(h, component.WithName("${NAME}"), component.WithNameFunc(strings.ToLower))
[ ] 4. 客户端路由
      - 单体: ${NAME}.ping
      - 集群: <serverType>.${NAME}.ping（与 mailbox 同进程则为 account.${NAME}.ping）
[ ] 5. 验收
      - go test ./internal/domain/${NAME}/ ./internal/services/${NAME}/
      - go test ./...
      - 对照 docs/adding-a-service.md、docs/db-load-layer.md 与 mailbox 金样

会话鉴权: handler 内使用 sessionx.RequireUID / RequireSession（已写入 stub）。
EOF
