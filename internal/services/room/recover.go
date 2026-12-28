package room

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

// Recover 在 room 进程启动时重建本机实例房：
// 目录里 serverId 等于本进程的键重新挂回内存 registry，并回写目录（rebind，同时续上租约）；
// 缺 roomId 或 serverId 的坏键删除。删除失败记日志，不得把该键当作已清理；其它本进程有效房间仍恢复。
// 其它副本的键不动。
// 租约已到期的键不会出现在 List 中，因此窗口外的同一 serverId 重启不会复活旧房。
// 成员映射不恢复，玩家需重新 enter。etcd Groups 中仍在、且会话仍绑在该房的成员可继续 say；仍绑定的房主可继续 kick。
func (r *Room) Recover(ctx context.Context) error {
	if r == nil || r.loc == nil || r.app == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	self := strings.TrimSpace(r.app.GetServerID())
	if self == "" {
		return fmt.Errorf("room recover: empty server id")
	}
	items, err := r.loc.List(ctx)
	if err != nil {
		return err
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	for _, b := range items {
		roomID := strings.TrimSpace(b.RoomID)
		sid := strings.TrimSpace(b.ServerID)
		if roomID == "" || sid == "" {
			if roomID != "" {
				if err := r.loc.Delete(ctx, roomID); err != nil {
					// 删除失败时键仍在目录里，不得当作已清理；跳过该坏键，继续恢复其它房间。
					log.Printf("room recover: delete bad directory key %s failed: %v", roomID, err)
				}
			}
			continue
		}
		if sid != self {
			continue
		}
		if err := r.rebindOwned(ctx, roomID, b.Owner); err != nil {
			return err
		}
	}
	return nil
}

// ensureOwned 在本机 registry 未命中时，若目录仍指向本进程则懒恢复该房。
// 恢复失败时记日志，该房仍不在 registry 中，下一次请求会重新尝试。
// 调用方须已持有 instMu。
func (r *Room) ensureOwned(ctx context.Context, roomID string) {
	roomID = strings.TrimSpace(roomID)
	if r == nil || roomID == "" {
		return
	}
	r.dropLostRooms()
	if r.owned.has(roomID) || r.loc == nil {
		return
	}
	sid, owner, found, err := r.loc.GetOwned(ctx, roomID)
	if err != nil {
		log.Printf("room: lazy recover lookup %s failed: %v", roomID, err)
		return
	}
	if !found {
		return
	}
	if strings.TrimSpace(sid) != r.app.GetServerID() {
		return
	}
	if err := r.rebindOwned(ctx, roomID, owner); err != nil {
		log.Printf("room: lazy recover %s failed: %v", roomID, err)
	}
}

// rebindOwned 先回写目录并续上租约，成功后才登记到 registry。
// 回写失败时不新增持有；重复 Recover 时已持有的房间保持原样。
// 恢复失败时记下该房，供 KeepLocatorAlive 重试。
func (r *Room) rebindOwned(ctx context.Context, roomID, owner string) error {
	if err := r.tryRebindOwned(ctx, roomID, owner); err != nil {
		if !errors.Is(err, errGroupLost) {
			r.markRebindRetry(roomID)
		}
		return err
	}
	delete(r.rebindRetry, roomID)
	return nil
}

func (r *Room) tryRebindOwned(ctx context.Context, roomID, owner string) error {
	self := r.app.GetServerID()
	if err := r.indexInstanceGroup(ctx, roomID, self); err != nil {
		return err
	}
	if err := r.app.GroupCreate(ctx, InstanceGroup(roomID)); err != nil && !errors.Is(err, constants.ErrGroupAlreadyExists) {
		return err
	}
	if store, ok := r.loc.(revocationStore); ok {
		rev, err := store.revokedBinds(ctx, roomID)
		if err != nil {
			return err
		}
		merged := mergeRevocations(r.owned.revocations(roomID), rev)
		if err := r.putDirectory(ctx, roomID, self, owner, merged); err != nil {
			return err
		}
		r.owned.put(roomID, strings.TrimSpace(owner))
		for _, uid := range rev.revoked {
			r.owned.revoke(roomID, uid, slices.Contains(rev.pendingExit, uid))
		}
		return nil
	}
	if err := r.loc.PutOwned(ctx, roomID, self, owner); err != nil {
		return err
	}
	r.owned.put(roomID, strings.TrimSpace(owner))
	return nil
}

// markRebindRetry 记录待重试的恢复，数量不超过本进程房间上限。
func (r *Room) markRebindRetry(roomID string) {
	if r.owned.has(roomID) {
		return
	}
	if _, ok := r.rebindRetry[roomID]; ok {
		return
	}
	if len(r.rebindRetry) >= r.maxRoomsPerProcess() {
		if loc, ok := r.loc.(interface{ forgetUnowned(string) }); ok {
			loc.forgetUnowned(roomID)
		}
		return
	}
	if r.rebindRetry == nil {
		r.rebindRetry = make(map[string]struct{})
	}
	r.rebindRetry[roomID] = struct{}{}
}

// retryRebinds 重试失败的恢复。调用方须持有 instMu。
// 目录键已消失或改属其它进程时放弃，并清掉目录中残留的本地记录；出错时保留剩余记录，下一拍再试。
func (r *Room) retryRebinds(ctx context.Context) error {
	for roomID := range r.rebindRetry {
		if r.owned.has(roomID) {
			delete(r.rebindRetry, roomID)
			continue
		}
		sid, owner, found, err := r.loc.GetOwned(ctx, roomID)
		if err != nil {
			return fmt.Errorf("room rebind retry %s: %w", roomID, err)
		}
		if !found || strings.TrimSpace(sid) != r.app.GetServerID() {
			delete(r.rebindRetry, roomID)
			if loc, ok := r.loc.(interface{ forgetUnowned(string) }); ok {
				loc.forgetUnowned(roomID)
			}
			continue
		}
		if err := r.rebindOwned(ctx, roomID, owner); err != nil {
			if errors.Is(err, errGroupLost) {
				delete(r.rebindRetry, roomID)
				continue
			}
			return fmt.Errorf("room rebind retry %s: %w", roomID, err)
		}
	}
	return nil
}

// dropLostRooms 丢掉 Group 已被其它副本清理的实例房。调用方须持有 instMu。
// 成员关系已随 Group 删除，重新发布只会得到空房；丢掉后玩家可重新建房或进房。
func (r *Room) dropLostRooms() {
	loc := r.cleanupLocator()
	if loc == nil {
		return
	}
	for _, roomID := range loc.takeLostGroups() {
		r.owned.remove(roomID)
		delete(r.rebindRetry, roomID)
		for uid, rid := range r.uidRoom {
			if rid == roomID {
				delete(r.uidRoom, uid)
			}
		}
		log.Printf("room: dropped %s after its group was cleaned up", roomID)
	}
}

// mergeRevocations 按 registry.revoke 的规则合并撤销记录，结果去重并排序。
func mergeRevocations(cur, next bindRevocations) bindRevocations {
	all := make(map[string]bool, len(cur.revoked)+len(next.revoked))
	for _, rev := range []bindRevocations{cur, next} {
		for _, uid := range rev.revoked {
			all[uid] = all[uid] || slices.Contains(rev.pendingExit, uid)
		}
	}
	var out bindRevocations
	for uid, pendingExit := range all {
		out.revoked = append(out.revoked, uid)
		if pendingExit {
			out.pendingExit = append(out.pendingExit, uid)
		}
	}
	slices.Sort(out.revoked)
	slices.Sort(out.pendingExit)
	return out
}
