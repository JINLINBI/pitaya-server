package room

import (
	"context"
	"errors"
	"log"
	"slices"
	"strings"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// pushSession 把实例房会话状态推到 connector。单体 frontend 会话本身就是权威，视为成功。
func pushSession(ctx context.Context, s session.Session) error {
	err := s.PushToFront(ctx)
	if errors.Is(err, constants.ErrFrontSessionCantPushToFront) {
		return nil
	}
	return err
}

// withRollbackErr 在回滚也失败时把回滚错误并入原错误。
func withRollbackErr(err, rollbackErr error) error {
	if rollbackErr == nil {
		return err
	}
	return errors.Join(err, rollbackErr)
}

// revocationStore 由目录实现，把撤销绑定列表与目录项存在一起，供 account 和重启后的 owner 读取。
type revocationStore interface {
	PutRevokedBinds(ctx context.Context, roomID, serverID, owner string, revoked []string) error
	RevokedBinds(ctx context.Context, roomID string) ([]string, error)
}

// LocatorBindRevoked 查询目录中该 uid 对 roomID 的会话绑定是否已被撤销。
func LocatorBindRevoked(ctx context.Context, loc interface{}, roomID, uid string) (bool, error) {
	store, ok := loc.(revocationStore)
	if !ok {
		return false, nil
	}
	revoked, err := store.RevokedBinds(ctx, strings.TrimSpace(roomID))
	if err != nil {
		return false, err
	}
	return slices.Contains(revoked, strings.TrimSpace(uid)), nil
}

// InstanceBindRevoked 判断该 uid 对 roomID 的会话绑定是否已被撤销。
func (r *Room) InstanceBindRevoked(ctx context.Context, roomID, uid string) (bool, error) {
	if r == nil {
		return false, nil
	}
	roomID = strings.TrimSpace(roomID)
	uid = strings.TrimSpace(uid)
	if roomID == "" || uid == "" {
		return false, nil
	}
	r.instMu.Lock()
	defer r.instMu.Unlock()
	r.ensureOwned(ctx, roomID)
	if r.owned.has(roomID) {
		return r.owned.isRevoked(roomID, uid), nil
	}
	return LocatorBindRevoked(ctx, r.loc, roomID, uid)
}

// putDirectory 回写本进程持有房间的目录项，并带上撤销绑定列表。
func (r *Room) putDirectory(ctx context.Context, roomID, serverID, owner string, revoked []string) error {
	if store, ok := r.loc.(revocationStore); ok {
		return store.PutRevokedBinds(ctx, roomID, serverID, owner, revoked)
	}
	return r.loc.PutOwned(ctx, roomID, serverID, owner)
}

// pushUnbind 推送已解开 roomID 绑定的会话。
// 推送失败时 connector 可能仍保留旧绑定，因此在 owner 上撤销该 uid 对本房的绑定。
// 推送成功后 connector 已不再绑着本房，可以去掉撤销记录。
func (r *Room) pushUnbind(ctx context.Context, s session.Session, roomID string) error {
	uid := s.UID()
	if err := pushSession(ctx, s); err != nil {
		return withRollbackErr(err, r.revokeBind(ctx, roomID, uid))
	}
	if err := r.restoreBind(ctx, roomID, uid); err != nil {
		log.Printf("room: clear revoked bind %s/%s failed: %v", roomID, uid, err)
	}
	return nil
}

func (r *Room) revokeBind(ctx context.Context, roomID, uid string) error {
	if !r.owned.has(roomID) {
		return nil
	}
	r.owned.setRevoked(roomID, uid, true)
	if _, ok := r.loc.(revocationStore); !ok {
		return nil
	}
	return r.putDirectory(ctx, roomID, r.app.GetServerID(), r.owned.owner(roomID), r.owned.revokedList(roomID))
}

func (r *Room) restoreBind(ctx context.Context, roomID, uid string) error {
	if !r.owned.isRevoked(roomID, uid) {
		return nil
	}
	if _, ok := r.loc.(revocationStore); ok {
		next := slices.DeleteFunc(r.owned.revokedList(roomID), func(v string) bool { return v == uid })
		if err := r.putDirectory(ctx, roomID, r.app.GetServerID(), r.owned.owner(roomID), next); err != nil {
			return err
		}
	}
	r.owned.setRevoked(roomID, uid, false)
	return nil
}
