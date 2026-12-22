package cfgmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// ClusterSubject 集群配置快照 NATS 主题（勿与 Pitaya RPC / push 主题混用）。
const ClusterSubject = "pitaya.cfg.snapshot"

const publishTimeout = 3 * time.Second

// Notifier 把本机成功加载的快照发给其他集群进程。
type Notifier interface {
	Publish(ctx context.Context, snap Snapshot) error
}

const catchUpInterval = 15 * time.Second

// ClusterSync 集群订阅句柄。
type ClusterSync struct {
	nc          *nats.Conn
	sub         *nats.Subscription
	store       *EtcdStore
	watchCancel context.CancelFunc
	watchWG     sync.WaitGroup
}

// ResolveOrigin 集群通知里的来源标识（稳定 ID 优先）。
func ResolveOrigin(serverType string) string {
	for _, key := range []string{"PITAYA_SERVER_ID", "PITAYA_SERVER_SERIAL"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	t := strings.TrimSpace(serverType)
	if t == "" {
		t = "node"
	}
	return t + "@" + host
}

// StartClusterSync 连接 NATS、订阅快照，并从 etcd 拉取当前快照。
// 本机随后成功 Reload 会持久化并广播同一份 JSON。单体不要调用。
// 连接 / 拉取失败返回 error（fail-closed）。
func StartClusterSync(m *Manager, natsURL, origin string, etcdEndpoints []string) (*ClusterSync, error) {
	if m == nil {
		return nil, fmt.Errorf("cfg cluster sync: nil manager")
	}
	url := strings.TrimSpace(natsURL)
	if url == "" {
		return nil, fmt.Errorf("cfg cluster sync: empty nats url")
	}
	if origin == "" {
		origin = ResolveOrigin("")
	}
	store, err := NewEtcdStore(etcdEndpoints)
	if err != nil {
		return nil, err
	}
	nc, err := nats.Connect(url,
		nats.Name("pitaya-cfg-"+origin),
		nats.MaxReconnects(-1),
		nats.Timeout(5*time.Second),
	)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("cfg cluster sync connect: %w", err)
	}
	cs := &ClusterSync{nc: nc, store: store}
	sub, err := nc.Subscribe(ClusterSubject, func(msg *nats.Msg) {
		m.handleClusterMsg(msg.Data)
	})
	if err != nil {
		_ = cs.Close()
		return nil, fmt.Errorf("cfg cluster sync subscribe: %w", err)
	}
	cs.sub = sub
	if err := nc.Flush(); err != nil {
		_ = cs.Close()
		return nil, fmt.Errorf("cfg cluster sync flush: %w", err)
	}
	m.SetOrigin(origin)
	m.SetNotifier(natsNotifier{nc: nc})
	m.SetStore(store)
	if err := m.CatchUp(context.Background()); err != nil {
		m.SetNotifier(nil)
		m.SetStore(nil)
		_ = cs.Close()
		return nil, err
	}
	if err := m.SeedIfEmpty(context.Background()); err != nil {
		m.SetNotifier(nil)
		m.SetStore(nil)
		_ = cs.Close()
		return nil, err
	}
	if err := cs.startRuntimeCatchUp(m); err != nil {
		m.SetNotifier(nil)
		m.SetStore(nil)
		_ = cs.Close()
		return nil, err
	}
	log.Printf("cfg cluster sync enabled subject=%s origin=%s store=%s", ClusterSubject, origin, EtcdSnapshotKey)
	return cs, nil
}

func (cs *ClusterSync) startRuntimeCatchUp(m *Manager) error {
	if cs == nil || m == nil || cs.store == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cs.watchCancel = cancel
	watchCh, err := cs.store.Watch(ctx)
	if err != nil {
		cancel()
		cs.watchCancel = nil
		return fmt.Errorf("cfg cluster watch: %w", err)
	}
	cs.watchWG.Add(1)
	go func() {
		defer cs.watchWG.Done()
		runRuntimeCatchUp(ctx, m, cs.store, watchCh, catchUpInterval)
	}()
	return nil
}

// runRuntimeCatchUp 在进程仍运行时持续追上错过的快照。
// watch 通道关闭时 CatchUp 一次并重开 watch；重开失败则靠周期 CatchUp，直到 ctx 取消。
func runRuntimeCatchUp(ctx context.Context, m *Manager, watcher SnapshotWatcher, watchCh <-chan struct{}, interval time.Duration) {
	if interval <= 0 {
		interval = catchUpInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	backoff := time.Second
	if interval < backoff {
		backoff = interval
	}

	runCatchUp := func(reason string) {
		if err := m.CatchUp(context.Background()); err != nil {
			log.Printf("cfg runtime catch-up (%s) failed (keeping previous): %v", reason, err)
		}
	}

	var retry <-chan time.Time
	reopenWatch := func() {
		if watcher == nil || ctx.Err() != nil {
			return
		}
		ch, err := watcher.Watch(ctx)
		if err != nil {
			log.Printf("cfg cluster watch restart failed: %v", err)
			retry = time.After(backoff)
			return
		}
		watchCh = ch
		retry = nil
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-retry:
			retry = nil
			if watchCh == nil {
				reopenWatch()
			}
		case _, ok := <-watchCh:
			if !ok {
				watchCh = nil
				if ctx.Err() != nil {
					return
				}
				runCatchUp("watch-closed")
				retry = time.After(backoff)
				continue
			}
			runCatchUp("etcd-watch")
		case <-ticker.C:
			runCatchUp("periodic")
			if watchCh == nil && retry == nil {
				reopenWatch()
			}
		}
	}
}

// Close 取消订阅并关闭本组件的 NATS 连接。
func (cs *ClusterSync) Close() error {
	if cs == nil {
		return nil
	}
	if cs.watchCancel != nil {
		cs.watchCancel()
		cs.watchCancel = nil
		cs.watchWG.Wait()
	}
	if cs.sub != nil {
		_ = cs.sub.Unsubscribe()
		cs.sub = nil
	}
	if cs.nc != nil {
		cs.nc.Close()
		cs.nc = nil
	}
	if cs.store != nil {
		_ = cs.store.Close()
		cs.store = nil
	}
	return nil
}

type natsNotifier struct {
	nc *nats.Conn
}

func (n natsNotifier) Publish(ctx context.Context, snap Snapshot) error {
	if n.nc == nil {
		return fmt.Errorf("nats closed")
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	if err := n.nc.Publish(ClusterSubject, raw); err != nil {
		return err
	}
	timeout := publishTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remain := time.Until(deadline); remain > 0 && remain < timeout {
			timeout = remain
		}
	}
	return n.nc.FlushTimeout(timeout)
}

func (m *Manager) handleClusterMsg(raw []byte) {
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		log.Printf("cfg cluster snapshot rejected (keeping previous): %v", err)
		return
	}
	if err := m.ApplyRemote(snap); err != nil {
		log.Printf("cfg cluster snapshot rejected (keeping previous): %v", err)
	}
}

// MemoryBus 进程内假总线，供单测模拟多节点通知。
type MemoryBus struct {
	mu   sync.Mutex
	subs []func(Snapshot)
}

// Subscribe 注册接收端；返回的函数用于退订。
func (b *MemoryBus) Subscribe(fn func(Snapshot)) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	idx := len(b.subs)
	b.subs = append(b.subs, fn)
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if idx < len(b.subs) {
			b.subs[idx] = nil
		}
	}
}

// Publish 同步投递给当前订阅者（含发布方，便于测回环）。
func (b *MemoryBus) Publish(_ context.Context, snap Snapshot) error {
	b.mu.Lock()
	subs := append([]func(Snapshot){}, b.subs...)
	b.mu.Unlock()
	for _, fn := range subs {
		if fn != nil {
			fn(snap)
		}
	}
	return nil
}
