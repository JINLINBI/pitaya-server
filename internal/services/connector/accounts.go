package connector

import (
	"context"
	"errors"
	"fmt"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/services/account/accountpb"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
)

// AccountGate 在 bind 时复查账户是否仍可绑定。
type AccountGate interface {
	EnsureBindable(ctx context.Context, playerID string) error
}

// LocalAccounts 用本进程账户库复查（单体）。
type LocalAccounts struct {
	Accounts *domain.Service
}

// EnsureBindable 查本地账户库。
func (l LocalAccounts) EnsureBindable(ctx context.Context, playerID string) error {
	if l.Accounts == nil {
		return domain.ErrAccountLookup
	}
	return l.Accounts.EnsureBindable(ctx, playerID)
}

// ClusterAccounts 经内部 RPC 向 account 复查（集群 connector 不连库）。
type ClusterAccounts struct {
	App pitaya.Pitaya
}

// EnsureBindable 向 account 发起 CheckBind；RPC 失败 fail-closed。
func (c ClusterAccounts) EnsureBindable(ctx context.Context, playerID string) error {
	if c.App == nil {
		return domain.ErrAccountLookup
	}
	reply := &accountpb.BindCheckResp{}
	err := c.App.RPC(ctx, "account.account.checkbind", reply, &accountpb.BindCheckReq{PlayerId: playerID})
	if err != nil {
		return fmt.Errorf("%w: %v", domain.ErrAccountLookup, err)
	}
	switch reply.GetCode() {
	case 200:
		return nil
	case 403:
		return domain.ErrAccountDisabled
	case 401:
		return domain.ErrAccountNotFound
	default:
		msg := reply.GetMsg()
		if msg == "" {
			msg = "unexpected bind check response"
		}
		return fmt.Errorf("%w: %s", domain.ErrAccountLookup, msg)
	}
}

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
