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

// RequireUID 从请求 ctx 取出已绑定的玩家 UID；未登录返回 ErrNotBound。
func RequireUID(ctx context.Context) (string, error) {
	s, err := RequireSession(ctx)
	if err != nil {
		return "", err
	}
	return s.UID(), nil
}

// RequireSession 从请求 ctx 取出已绑定会话；未登录返回 ErrNotBound。
func RequireSession(ctx context.Context) (session.Session, error) {
	s := sessionFromCtx(ctx)
	if s == nil || s.UID() == "" {
		return nil, ErrNotBound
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
