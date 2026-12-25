package account

import (
	"context"
	"errors"
	"strings"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/services/account/accountpb"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
)

// Remote 账户内部 RPC（非客户端路由）。
type Remote struct {
	component.Base
	accounts *domain.Service
}

// NewRemote 创建内部 RPC 组件。
func NewRemote(accounts *domain.Service) *Remote {
	return &Remote{accounts: accounts}
}

// CheckBind 供 connector.bind 与业务路由复查账户是否仍启用。
func (r *Remote) CheckBind(ctx context.Context, req *accountpb.BindCheckReq) (*accountpb.BindCheckResp, error) {
	if r.accounts == nil {
		return nil, pitaya.Error(errors.New("account service unavailable"), "CN-ACCOUNT", nil)
	}
	if req == nil || strings.TrimSpace(req.GetPlayerId()) == "" {
		return &accountpb.BindCheckResp{Code: 401, Msg: "account not found"}, nil
	}
	err := r.accounts.EnsureBindable(ctx, req.GetPlayerId())
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrAccountDisabled):
			return &accountpb.BindCheckResp{Code: 403, Msg: "account disabled"}, nil
		case errors.Is(err, domain.ErrAccountNotFound):
			return &accountpb.BindCheckResp{Code: 401, Msg: "account not found"}, nil
		default:
			return nil, err
		}
	}
	return &accountpb.BindCheckResp{Code: 200, Msg: "ok"}, nil
}
