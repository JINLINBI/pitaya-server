// Package handlertest 给 handler 集成测提供已绑定 / 未绑定会话上下文。
// 新服务对照 mailbox_handler_test.go：不要启动完整 Pitaya，只构造 Handler + session ctx。
package handlertest

import (
	"context"

	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// Bound 返回带已 Bind UID 的请求上下文。
func Bound(uid string) context.Context {
	sessionx.SetAccountGateIfNil(sessionx.AllowAllGate{})
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, false, uid)
	return context.WithValue(context.Background(), constants.SessionCtxKey, s)
}

// Unbound 返回有会话但未 Bind 的请求上下文。
func Unbound() context.Context {
	pool := session.NewSessionPool()
	s := pool.NewSession(nil, false)
	return context.WithValue(context.Background(), constants.SessionCtxKey, s)
}
