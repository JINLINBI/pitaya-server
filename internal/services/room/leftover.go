package room

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

const (
	defaultLeftoverRetryInterval = time.Second
	leftoverRemoveTimeout        = 5 * time.Second
)

// leftoverRetry 管理 owner 进程上补退 leftover 成员的后台循环。
type leftoverRetry struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool
}

func memberGone(err error) bool {
	return errors.Is(err, constants.ErrMemberNotFound) || errors.Is(err, constants.ErrGroupNotFound)
}

// AfterInit 在 Pitaya 启动组件后开始后台补退 leftover 成员。
func (r *Room) AfterInit() {
	r.startLeftoverRetry()
}

// BeforeShutdown 停止后台补退循环，并等它退出。
func (r *Room) BeforeShutdown() {
	r.stopLeftoverRetry()
}

// Shutdown 确保后台补退循环已停止。
func (r *Room) Shutdown() {
	r.stopLeftoverRetry()
}

func (r *Room) startLeftoverRetry() {
	l := &r.leftoverRetry
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cancel != nil || l.stopped || r.app == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	l.cancel, l.done = cancel, done
	go func() {
		defer close(done)
		ticker := time.NewTicker(defaultLeftoverRetryInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				r.retryLeftovers(ctx)
			}
		}
	}()
}

func (r *Room) stopLeftoverRetry() {
	l := &r.leftoverRetry
	l.mu.Lock()
	l.stopped = true
	cancel, done := l.cancel, l.done
	l.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

func (r *Room) retryLeftovers(ctx context.Context) {
	for _, m := range r.owned.allLeftovers() {
		if ctx.Err() != nil {
			return
		}
		r.retryLeftover(ctx, m)
	}
}

// retryLeftover 在 instMu 下补退一个 leftover 成员，与 Enter 串行。
// 已成功重新绑定该房的玩家不再退组。补退不回收空房，也不改会话上的补退标记或撤销记录。
func (r *Room) retryLeftover(ctx context.Context, m leftoverMember) {
	r.instMu.Lock()
	defer r.instMu.Unlock()
	if ctx.Err() != nil || !r.owned.isLeftover(m.roomID, m.uid) {
		return
	}
	if r.uidRoom[m.uid] == m.roomID {
		r.owned.dropLeftover(m.roomID, m.uid)
		return
	}
	removeCtx, cancel := context.WithTimeout(ctx, leftoverRemoveTimeout)
	defer cancel()
	err := r.app.GroupRemoveMember(removeCtx, InstanceGroup(m.roomID), m.uid)
	if err != nil && !memberGone(err) {
		if ctx.Err() == nil {
			log.Printf("room: retry removing leftover member %s/%s failed: %v", m.roomID, m.uid, err)
		}
		return
	}
	r.owned.dropLeftover(m.roomID, m.uid)
}

// activeInstanceMembers 去掉 owner 记录的 leftover 成员。
func (r *Room) activeInstanceMembers(roomID string, members []string) []string {
	if !r.owned.hasLeftovers(roomID) {
		return members
	}
	out := make([]string, 0, len(members))
	for _, uid := range members {
		if !r.owned.isLeftover(roomID, uid) {
			out = append(out, uid)
		}
	}
	return out
}

// broadcastInstance 向实例房广播；有 leftover 成员时只推给其余成员。调用方须持有 instMu。
func (r *Room) broadcastInstance(ctx context.Context, roomID string, members []string, route string, v interface{}) error {
	if !r.owned.hasLeftovers(roomID) {
		return r.app.GroupBroadcast(ctx, r.frontendType, InstanceGroup(roomID), route, v)
	}
	return r.pushActiveMembers(roomID, members, route, v)
}

func (r *Room) pushActiveMembers(roomID string, members []string, route string, v interface{}) error {
	recipients := r.activeInstanceMembers(roomID, members)
	if len(recipients) == 0 {
		return nil
	}
	_, err := r.app.SendPushToUsers(route, v, recipients, r.frontendType)
	return err
}

// broadcastSay 在 instMu 下决定实例房发言的接收者。
// 取成员列表失败时丢弃本次发言，避免退回整组广播而发给 leftover 成员。
func (r *Room) broadcastSay(ctx context.Context, roomID string, msg *UserMessage) {
	r.instMu.Lock()
	defer r.instMu.Unlock()
	group := InstanceGroup(roomID)
	if !r.owned.hasLeftovers(roomID) {
		_ = r.app.GroupBroadcast(ctx, r.frontendType, group, "onMessage", msg)
		return
	}
	members, err := r.app.GroupMembers(ctx, group)
	if err != nil {
		return
	}
	_ = r.pushActiveMembers(roomID, members, "onMessage", msg)
}
