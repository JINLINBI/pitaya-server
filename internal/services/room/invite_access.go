package room

import (
	"context"
	"errors"
	"strings"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

// LookupInstance 返回实例房 owner 进程与房主 uid。本机 registry 或目录能解析时 found=true。
func (r *Room) LookupInstance(ctx context.Context, roomID string) (serverID, owner string, found bool, err error) {
	if r == nil {
		return "", "", false, nil
	}
	roomID = strings.TrimSpace(roomID)
	if roomID == "" {
		return "", "", false, nil
	}
	r.instMu.Lock()
	r.ensureOwned(ctx, roomID)
	owned := r.owned.has(roomID)
	ownerUID := r.owned.owner(roomID)
	r.instMu.Unlock()
	if owned {
		return r.app.GetServerID(), ownerUID, true, nil
	}
	if r.loc == nil {
		return "", "", false, nil
	}
	return r.loc.GetOwned(ctx, roomID)
}

// IsInstanceMember 判断 uid 是否在 inst:{roomId} 内。房间 group 不存在时视为非成员。
// 邀请与绑队还须调用者会话当前房绑定对准该 roomId；失败回滚解绑后的 leftover 成员仍可能留在 Group 里。
func (r *Room) IsInstanceMember(ctx context.Context, roomID, uid string) (bool, error) {
	if r == nil || r.app == nil {
		return false, nil
	}
	roomID = strings.TrimSpace(roomID)
	uid = strings.TrimSpace(uid)
	if roomID == "" || uid == "" {
		return false, nil
	}
	in, err := r.app.GroupContainsMember(ctx, InstanceGroup(roomID), uid)
	if err != nil {
		if errors.Is(err, constants.ErrGroupNotFound) {
			return false, nil
		}
		return false, err
	}
	return in, nil
}
