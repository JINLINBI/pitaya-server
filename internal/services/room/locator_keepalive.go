package room

import (
	"context"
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

// KeepLocatorAlive 回写本进程实例房目录并续租。owner 宕机期间不调用；窗口内键仍在。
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
	ids := r.owned.ids()
	owners := make(map[string]string, len(ids))
	for _, id := range ids {
		owners[id] = r.owned.owner(id)
	}
	r.instMu.Unlock()

	for _, id := range ids {
		if err := r.loc.PutOwned(ctx, id, self, owners[id]); err != nil {
			return err
		}
	}
	if refresher, ok := r.loc.(ownerRefresher); ok {
		return refresher.RefreshOwner(ctx, self)
	}
	return nil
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
		_ = r.KeepLocatorAlive(context.Background())
	}
}
