package room

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"
)

// StartOwnerLease 若目录支持租约，由 room 进程启动续租。只读 locator 忽略。
func StartOwnerLease(ctx context.Context, loc Locator) error {
	if loc == nil {
		return nil
	}
	starter, ok := loc.(ownerLease)
	if !ok {
		return nil
	}
	return starter.StartOwner(ctx)
}

// KeepLocatorAlive 回写本进程仍持有的实例房目录并续租。
// 与空房回收共用 instMu：已回收的 roomId 不得被续租重新写入目录。
// owner 宕机期间不调用；窗口内键仍在。
func (r *Room) KeepLocatorAlive(ctx context.Context) error {
	if r == nil || r.loc == nil || r.app == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	self := strings.TrimSpace(r.app.GetServerID())
	if self == "" {
		return nil
	}

	r.instMu.Lock()
	defer r.instMu.Unlock()

	r.dropLostRooms()
	for _, id := range r.owned.ids() {
		if !r.owned.has(id) {
			continue
		}
		if err := r.putDirectory(ctx, id, self, r.owned.owner(id), r.owned.revocations(id)); err != nil {
			if errors.Is(err, errGroupLost) {
				continue
			}
			return err
		}
	}
	if refresher, ok := r.loc.(ownerRefresher); ok {
		err := refresher.RefreshOwner(ctx, self)
		r.dropLostRooms()
		if err != nil {
			return err
		}
	}
	return r.retryRebinds(ctx)
}

// StartLocatorKeepAlive 在 room 进程内按 LocatorRefreshInterval 续租。重复调用无效。
func (r *Room) StartLocatorKeepAlive() {
	if r == nil {
		return
	}
	r.keepOnce.Do(func() {
		go r.locatorKeepAliveLoop()
	})
}

func (r *Room) locatorKeepAliveLoop() {
	ticker := time.NewTicker(LocatorRefreshInterval)
	defer ticker.Stop()
	for range ticker.C {
		// 单拍失败只记日志；循环继续，后续成功仍回写剩余 registry 房间。
		_ = r.keepLocatorAliveTick()
	}
}

// keepLocatorAliveTick 是续租循环每拍调用。KeepLocatorAlive 失败时记下错误并返回给调用方，不吞掉。
// 已回收的 roomId 仍由 KeepLocatorAlive 只回写 registry 内房间，不会把已删目录键写回。
func (r *Room) keepLocatorAliveTick() error {
	if r == nil {
		return nil
	}
	if err := r.KeepLocatorAlive(context.Background()); err != nil {
		log.Printf("locator keepalive failed: %v", err)
		return err
	}
	return nil
}
