package room

import (
	"cmp"
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/topfreegames/pitaya/v3/pkg/constants"
)

const (
	defaultLeftoverRetryInterval = time.Second
	maxLeftoverRetryInterval     = 30 * time.Second
	leftoverRemoveTimeout        = 5 * time.Second
	leftoverLogInterval          = time.Minute
)

// leftoverRetry 管理 owner 进程上补退 leftover 成员的后台循环。
type leftoverRetry struct {
	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	stopped bool
	// resumeAfter 只由后台循环访问，下一轮从上一次失败的成员之后开始。
	resumeAfter *leftoverMember
}

func memberGone(err error) bool {
	return errors.Is(err, constants.ErrMemberNotFound) || errors.Is(err, constants.ErrGroupNotFound)
}

// AfterInit 在 Pitaya 启动组件后开始后台补退 leftover 成员与租约残留清理。
func (r *Room) AfterInit() {
	r.startLeftoverRetry()
	r.startLeaseCleanup()
}

// BeforeShutdown 停止后台循环，并等它们退出。
func (r *Room) BeforeShutdown() {
	r.stopLeftoverRetry()
	r.stopLeaseCleanup()
}

// Shutdown 确保后台循环已停止。
func (r *Room) Shutdown() {
	r.stopLeftoverRetry()
	r.stopLeaseCleanup()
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
		delay := defaultLeftoverRetryInterval
		timer := time.NewTimer(delay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				delay = nextLeftoverDelay(delay, r.retryLeftovers(ctx))
				timer.Reset(delay)
			}
		}
	}()
}

// nextLeftoverDelay 在补退失败时指数退避，成功后恢复默认间隔。
func nextLeftoverDelay(prev time.Duration, failed bool) time.Duration {
	if !failed {
		return defaultLeftoverRetryInterval
	}
	return min(prev*2, maxLeftoverRetryInterval)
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

func compareLeftover(a, b leftoverMember) int {
	return cmp.Or(cmp.Compare(a.roomID, b.roomID), cmp.Compare(a.uid, b.uid))
}

// retryLeftovers 补退一轮 leftover 成员。遇到失败即结束本轮，避免故障期间连续占用 instMu。
func (r *Room) retryLeftovers(ctx context.Context) (failed bool) {
	pending := r.owned.allLeftovers()
	slices.SortFunc(pending, compareLeftover)
	if after := r.leftoverRetry.resumeAfter; after != nil {
		start, found := slices.BinarySearchFunc(pending, *after, compareLeftover)
		if found {
			start++
		}
		pending = slices.Concat(pending[start:], pending[:start])
		r.leftoverRetry.resumeAfter = nil
	}
	for _, m := range pending {
		if ctx.Err() != nil {
			return false
		}
		if err := r.retryLeftover(ctx, m); err != nil {
			r.leftoverRetry.resumeAfter = &m
			return true
		}
	}
	return false
}

// retryLeftover 在 instMu 下补退一个 leftover 成员，与 Enter 串行。
// 已成功重新绑定该房的玩家不再退组。补退不回收空房，也不改会话上的补退标记或撤销记录。
func (r *Room) retryLeftover(ctx context.Context, m leftoverMember) error {
	r.instMu.Lock()
	defer r.instMu.Unlock()
	if ctx.Err() != nil || !r.owned.isLeftover(m.roomID, m.uid) {
		return nil
	}
	if r.uidRoom[m.uid] == m.roomID {
		r.owned.dropLeftover(m.roomID, m.uid)
		return nil
	}
	removeCtx, cancel := context.WithTimeout(ctx, leftoverRemoveTimeout)
	defer cancel()
	err := r.app.GroupRemoveMember(removeCtx, InstanceGroup(m.roomID), m.uid)
	if err != nil && !memberGone(err) {
		if ctx.Err() == nil && r.owned.allowLeftoverLog(m.roomID, m.uid, time.Now(), leftoverLogInterval) {
			log.Printf("room: retry removing leftover member %s/%s failed: %v", m.roomID, m.uid, err)
		}
		return err
	}
	r.owned.dropLeftover(m.roomID, m.uid)
	return nil
}

// activeInstanceMembers 去掉 owner 记录的 leftover 成员。
func (r *Room) activeInstanceMembers(roomID string, members []string) []string {
	return r.owned.withoutLeftovers(roomID, members)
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

// broadcastSay 不持有 instMu。先取成员列表，再按 registry 中最新的 leftover 记录过滤后推送。
// 取成员列表失败时丢弃本次发言，避免退回整组广播而发给 leftover 成员。
func (r *Room) broadcastSay(ctx context.Context, roomID string, msg *UserMessage) {
	members, err := r.app.GroupMembers(ctx, InstanceGroup(roomID))
	if err != nil {
		return
	}
	_ = r.pushActiveMembers(roomID, members, "onMessage", msg)
}
