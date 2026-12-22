package account

import (
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/platform/ratelimit"
)

// Deps 账户 Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	Accounts      *domain.Service
	RegisterLimit *ratelimit.Limiter
	LoginLimit    *ratelimit.Limiter
}
