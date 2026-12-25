package sessionx

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/services/account/accountpb"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
)

// AccountGate 复查已绑定会话对应账户是否仍启用。
type AccountGate interface {
	EnsureBindable(ctx context.Context, playerID string) error
}

var (
	gateMu sync.RWMutex
	gate   AccountGate
)

// SetAccountGate 设置进程级账户复查门。业务路由 fail-closed：未设置则拒绝。
func SetAccountGate(g AccountGate) {
	gateMu.Lock()
	gate = g
	gateMu.Unlock()
}

// SetAccountGateIfNil 仅在尚未设置时安装门，供 handler 测试保留既有绑定夹具。
func SetAccountGateIfNil(g AccountGate) {
	gateMu.Lock()
	if gate == nil {
		gate = g
	}
	gateMu.Unlock()
}

func currentGate() AccountGate {
	gateMu.RLock()
	defer gateMu.RUnlock()
	return gate
}

// LocalAccounts 用本进程账户库复查（单体 / account）。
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

// ClusterAccounts 经内部 RPC 向 account 复查（connector / room 不连库）。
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

// AuthReject 把会话 / 账户复查错误映射为客户端响应码。
func AuthReject(err error) (int, string) {
	switch {
	case err == nil:
		return 200, "ok"
	case errors.Is(err, ErrNotBound):
		return 401, "not logged in"
	case errors.Is(err, domain.ErrAccountDisabled):
		return 403, "account disabled"
	case errors.Is(err, domain.ErrAccountNotFound):
		return 401, "account not found"
	default:
		return 503, "account lookup failed"
	}
}

func recheckAccount(ctx context.Context, uid string) error {
	uid = strings.TrimSpace(uid)
	// JWT bind 的 UID 是十进制 player_id；ALLOW_DEMO_LOGIN 绑的是用户名，保持原演示路径。
	if !numericPlayerID(uid) {
		return nil
	}
	g := currentGate()
	if g == nil {
		return domain.ErrAccountLookup
	}
	return g.EnsureBindable(ctx, uid)
}

func numericPlayerID(uid string) bool {
	id, err := strconv.ParseUint(uid, 10, 64)
	return err == nil && id > 0
}

// AllowAllGate 测试用：已绑定会话一律视为账户仍启用。
type AllowAllGate struct{}

// EnsureBindable 测试夹具不查库。
func (AllowAllGate) EnsureBindable(context.Context, string) error { return nil }
