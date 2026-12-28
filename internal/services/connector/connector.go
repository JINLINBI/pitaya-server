package connector

import (
	"context"
	"errors"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/component"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// LoginReq 兼容 demo：仅 ALLOW_DEMO_LOGIN 时可用。
type LoginReq struct {
	Username string `json:"username"`
}

// LoginResp 登录响应。
type LoginResp struct {
	Code int    `json:"code"`
	UID  string `json:"uid"`
	Msg  string `json:"msg"`
}

// BindReq 使用 JWT 绑定会话。
type BindReq struct {
	Token string `json:"token"`
}

// BindResp 绑定结果。
type BindResp struct {
	Code int    `json:"code"`
	UID  string `json:"uid"`
	Msg  string `json:"msg"`
}

var errSessionMissing = errors.New("session missing")

// Connector 前端连接器：会话绑定。
type Connector struct {
	component.Base
	app  pitaya.Pitaya
	deps Deps
}

// New 创建 Connector。
func New(app pitaya.Pitaya, d Deps) *Connector {
	return &Connector{app: app, deps: d}
}

// Login 无密码 demo 登录（ALLOW_DEMO_LOGIN=1）。
func (c *Connector) Login(ctx context.Context, req *LoginReq) (*LoginResp, error) {
	if !c.deps.Settings.AllowDemoLogin {
		return &LoginResp{Code: 403, Msg: "demo login disabled"}, nil
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		return &LoginResp{Code: 400, Msg: "username required"}, nil
	}
	s := c.sessionFromCtx(ctx)
	if s == nil {
		return nil, pitaya.Error(errSessionMissing, "CN-LOGIN", map[string]string{"failed": "session"})
	}
	uid := sessionx.DemoUID(username)
	if err := s.Bind(ctx, uid); err != nil {
		return nil, pitaya.Error(err, "CN-LOGIN", map[string]string{"failed": "bind"})
	}
	_ = s.Set("username", username)
	return &LoginResp{Code: 200, UID: uid, Msg: "ok"}, nil
}

// Bind 校验 JWT，复查账户仍启用，再绑定 Pitaya 会话。
func (c *Connector) Bind(ctx context.Context, req *BindReq) (*BindResp, error) {
	if req == nil {
		return &BindResp{Code: 401, Msg: "invalid token"}, nil
	}
	token := strings.TrimSpace(req.Token)
	if c.deps.JWT == nil {
		return &BindResp{Code: 401, Msg: "invalid token"}, nil
	}
	claims, err := c.deps.JWT.VerifyClaims(token)
	if err != nil {
		return &BindResp{Code: 401, Msg: "invalid token"}, nil
	}
	playerID := claims.PlayerID
	if c.deps.Accounts == nil {
		return &BindResp{Code: 503, Msg: "account lookup failed"}, nil
	}
	if err := c.deps.Accounts.EnsureBindable(ctx, playerID); err != nil {
		code, msg := MapBindCheckErr(err)
		return &BindResp{Code: code, Msg: msg}, nil
	}
	s := c.sessionFromCtx(ctx)
	if s == nil {
		return nil, pitaya.Error(errSessionMissing, "CN-BIND", map[string]string{"failed": "session"})
	}
	if err := s.Bind(ctx, playerID); err != nil {
		return nil, pitaya.Error(err, "CN-BIND", map[string]string{"failed": "bind"})
	}
	_ = s.Set("player_id", playerID)
	if claims.Username != "" {
		_ = s.Set("username", claims.Username)
	}
	return &BindResp{Code: 200, UID: playerID, Msg: "ok"}, nil
}

func (c *Connector) sessionFromCtx(ctx context.Context) session.Session {
	if c.app != nil {
		return c.app.GetSessionFromCtx(ctx)
	}
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(constants.SessionCtxKey).(session.Session)
	return s
}
