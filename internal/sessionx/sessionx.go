// Package sessionx 提供业务 handler 共用的会话鉴权辅助。
package sessionx

import (
	"context"
	"errors"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// ErrNotBound 会话缺失或未 Bind UID。
var ErrNotBound = errors.New("session not bound")

// RequireUID 从请求 ctx 取出已绑定的玩家 UID，并复查账户仍启用；未登录返回 ErrNotBound。
func RequireUID(ctx context.Context) (string, error) {
	s, err := RequireSession(ctx)
	if err != nil {
		return "", err
	}
	return s.UID(), nil
}

// RequireSession 从请求 ctx 取出已绑定会话，并复查账户仍启用；未登录返回 ErrNotBound。
// 账户禁用、缺失或查库 / 集群 RPC 失败时拒绝该路由（fail-closed）。
// 账户禁用或缺失时同时踢掉会话；查库 / RPC 失败只拒绝本次路由。
func RequireSession(ctx context.Context) (session.Session, error) {
	s := sessionFromCtx(ctx)
	if s == nil || s.UID() == "" {
		return nil, ErrNotBound
	}
	if err := recheckAccount(ctx, s.UID()); err != nil {
		if accountRevoked(err) {
			kickSession(ctx, s, err)
		}
		return nil, err
	}
	return s, nil
}

func sessionFromCtx(ctx context.Context) session.Session {
	v := ctx.Value(constants.SessionCtxKey)
	if v == nil {
		return nil
	}
	s, ok := v.(session.Session)
	if !ok {
		return nil
	}
	return s
}
