package sessionx

import (
	"context"
	"errors"
	"fmt"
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

// DemoUIDPrefix 是演示登录 UID 的前缀，保证演示 UID 不会与十进制 player_id 重合。
const DemoUIDPrefix = "demo:"

var (
	gateMu      sync.RWMutex
	gate        AccountGate
	demoEnabled bool
)

// DemoUID 返回演示登录绑定的 UID。
func DemoUID(username string) string {
	return DemoUIDPrefix + username
}

// SetDemoLogin 设置本进程是否允许演示会话跳过账户复查。缺省关闭。
func SetDemoLogin(enabled bool) {
	gateMu.Lock()
	demoEnabled = enabled
	gateMu.Unlock()
}

func demoLoginEnabled() bool {
	gateMu.RLock()
	defer gateMu.RUnlock()
	return demoEnabled
}

// SetAccountGate 设置进程级账户复查门。业务路由 fail-closed：未设置则拒绝。
func SetAccountGate(g AccountGate) {
	gateMu.Lock()
	gate = g
	gateMu.Unlock()
}

// AccountGateInstalled 报告是否已设置进程级账户复查门。
func AccountGateInstalled() bool {
	return currentGate() != nil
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

// ClusterAccounts 经内部 RPC 向 account 复查（connector / room / 独立 backend）。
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
	// 只有开启演示登录时，connector.login 绑定的演示 UID 才跳过复查。
	// 其余 UID 一律交给账户门；非十进制 UID 会被真实账户门判为账户不存在。
	if demoLoginEnabled() && strings.HasPrefix(uid, DemoUIDPrefix) && len(uid) > len(DemoUIDPrefix) {
		return nil
	}
	uid = strings.TrimSpace(uid)
	g := currentGate()
	if g == nil {
		return domain.ErrAccountLookup
	}
	return g.EnsureBindable(ctx, uid)
}

// AllowAllGate 测试用：已绑定会话一律视为账户仍启用。
type AllowAllGate struct{}

// EnsureBindable 测试夹具不查库。
func (AllowAllGate) EnsureBindable(context.Context, string) error { return nil }
