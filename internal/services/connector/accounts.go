package connector

import (
	"errors"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
)

// AccountGate 在 bind 与业务路由时复查账户是否仍启用。
type AccountGate = sessionx.AccountGate

// LocalAccounts 用本进程账户库复查（单体 / account）。
type LocalAccounts = sessionx.LocalAccounts

// ClusterAccounts 经内部 RPC 向 account 复查（connector / room / 独立 backend）。
type ClusterAccounts = sessionx.ClusterAccounts

// MapBindCheckErr 把复查错误映射为 bind 响应码。
func MapBindCheckErr(err error) (int, string) {
	switch {
	case err == nil:
		return 200, "ok"
	case errors.Is(err, domain.ErrAccountDisabled):
		return 403, "account disabled"
	case errors.Is(err, domain.ErrAccountNotFound):
		return 401, "account not found"
	default:
		return 503, "account lookup failed"
	}
}
