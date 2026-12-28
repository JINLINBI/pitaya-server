package room

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/services/connector/sessionpb"
	"github.com/golang/protobuf/proto"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

const clearInstBindRoute = "connector.session.clearinstbind"

// TargetBindClearer 成功踢人后清掉目标会话上的实例房绑定。
// 单体在本进程 frontend 会话上清理；集群绑定在 connector，room backend 走内部 RPC。
type TargetBindClearer interface {
	ClearTargetInstanceBind(ctx context.Context, uid, roomID string) error
}

type sessionByUID interface {
	GetSessionByUID(uid string) session.Session
}

// frontendRPC 是集群清绑定用到的 Pitaya 子集。
type frontendRPC interface {
	GetServersByType(t string) (map[string]*cluster.Server, error)
	RPCTo(ctx context.Context, serverID, routeStr string, reply, arg proto.Message) error
}

// SetFrontendSessions 设置可按 uid 查找的 frontend 会话池（单体）。
func (r *Room) SetFrontendSessions(pool sessionByUID) {
	if r != nil {
		r.frontendSessions = pool
	}
}

// SetTargetBindClearer 设置成功 kick 后的目标解绑器；集群应设为 connector RPC。
func (r *Room) SetTargetBindClearer(c TargetBindClearer) {
	if r != nil {
		r.targetBinds = c
	}
}

// ClearFrontendInstanceBind 若会话当前房绑定对准 roomID，则清掉该绑定。
func ClearFrontendInstanceBind(s session.Session, roomID string) error {
	if s == nil {
		return nil
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" || sessionInstRoomID(s) != roomID {
		return nil
	}
	if err := s.Set(SessionInstRoomID, ""); err != nil {
		return err
	}
	if err := s.Set(SessionInstServerID, ""); err != nil {
		return err
	}
	return dropSessionLeavePending(s, roomID)
}

func clearTargetSessionBind(ctx context.Context, s session.Session, roomID string) error {
	if err := ClearFrontendInstanceBind(s, roomID); err != nil {
		return err
	}
	if s != nil && !s.GetIsFrontend() {
		return s.PushToFront(ctx)
	}
	return nil
}

func (r *Room) sessionPool() sessionByUID {
	if r == nil {
		return nil
	}
	if r.frontendSessions != nil {
		return r.frontendSessions
	}
	if session.DefaultSessionPool != nil {
		return session.DefaultSessionPool
	}
	return nil
}

// clearKickedTargetBind 成功退组后清掉目标会话绑定。
// 先查本进程 frontend 会话；未找到时再走集群 connector RPC。
func (r *Room) clearKickedTargetBind(ctx context.Context, uid, roomID string) error {
	if pool := r.sessionPool(); pool != nil {
		if s := pool.GetSessionByUID(uid); s != nil {
			return clearTargetSessionBind(ctx, s, roomID)
		}
	}
	if r.targetBinds != nil {
		return r.targetBinds.ClearTargetInstanceBind(ctx, uid, roomID)
	}
	return nil
}

type localTargetBindClearer struct {
	pool sessionByUID
}

// NewLocalTargetBindClearer 在本进程 frontend 会话池上清目标绑定。
func NewLocalTargetBindClearer(pool sessionByUID) TargetBindClearer {
	return &localTargetBindClearer{pool: pool}
}

func (c *localTargetBindClearer) ClearTargetInstanceBind(ctx context.Context, uid, roomID string) error {
	if c == nil || c.pool == nil {
		return fmt.Errorf("frontend session pool missing")
	}
	s := c.pool.GetSessionByUID(uid)
	if s == nil {
		return nil
	}
	return clearTargetSessionBind(ctx, s, roomID)
}

type clusterTargetBindClearer struct {
	app          frontendRPC
	frontendType string
}

type pitayaFrontendRPC struct {
	app pitaya.Pitaya
}

func (p pitayaFrontendRPC) GetServersByType(t string) (map[string]*cluster.Server, error) {
	return p.app.GetServersByType(t)
}

func (p pitayaFrontendRPC) RPCTo(ctx context.Context, serverID, routeStr string, reply, arg proto.Message) error {
	return p.app.RPCTo(ctx, serverID, routeStr, reply, arg)
}

// NewClusterTargetBindClearer 向全部 connector 发内部 RPC，由持有目标会话的 frontend 清绑定。
func NewClusterTargetBindClearer(app pitaya.Pitaya, frontendType string) TargetBindClearer {
	if frontendType == "" {
		frontendType = "connector"
	}
	return &clusterTargetBindClearer{app: pitayaFrontendRPC{app: app}, frontendType: frontendType}
}

func (c *clusterTargetBindClearer) ClearTargetInstanceBind(ctx context.Context, uid, roomID string) error {
	if c == nil || c.app == nil {
		return fmt.Errorf("cluster frontend rpc missing")
	}
	uid = strings.TrimSpace(uid)
	roomID = strings.TrimSpace(roomID)
	if uid == "" || roomID == "" {
		return fmt.Errorf("uid and roomId required")
	}
	servers, err := c.app.GetServersByType(c.frontendType)
	if err != nil {
		return err
	}
	if len(servers) == 0 {
		return fmt.Errorf("no %s servers available", c.frontendType)
	}
	req := &sessionpb.ClearInstBindReq{Uid: uid, RoomId: roomID}
	// 某个 connector 失败时继续尝试其余 connector，最后合并返回全部错误。
	var errs []error
	for _, sv := range servers {
		if sv == nil || sv.ID == "" {
			continue
		}
		reply := &sessionpb.ClearInstBindResp{}
		if err := c.app.RPCTo(ctx, sv.ID, clearInstBindRoute, reply, req); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", sv.ID, err))
			continue
		}
		if reply.GetCode() != 200 {
			msg := reply.GetMsg()
			if msg == "" {
				msg = "clear instance bind failed"
			}
			errs = append(errs, fmt.Errorf("%s: %s", sv.ID, msg))
		}
	}
	return errors.Join(errs...)
}
