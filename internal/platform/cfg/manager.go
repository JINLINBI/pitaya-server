package cfgmgr

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/fsnotify/fsnotify"
)

// Manager 原子持有 Luban Tables，支持热重载。
// Reload 失败时保留旧表（fail-closed）；成功才 Store。
type Manager struct {
	dataDir string
	val     atomic.Pointer[gencfg.Tables]

	mu       sync.Mutex
	applyMu  sync.Mutex // 串行化 Reload / CatchUp / ApplyRemote
	applyGen atomic.Uint64
	hash     string
	origin   string
	notifier Notifier
	store    SnapshotStore

	watchOnce sync.Once
	watchStop atomic.Pointer[context.CancelFunc]
}

// NewManager 加载并返回配置管理器。
func NewManager(dataDir string) (*Manager, error) {
	m := &Manager{dataDir: dataDir}
	if err := m.Reload(context.Background()); err != nil {
		return nil, err
	}
	return m, nil
}

// Get 返回当前配置快照。
func (m *Manager) Get() *gencfg.Tables {
	return m.val.Load()
}

// DataDir 返回配置数据目录。
func (m *Manager) DataDir() string {
	return m.dataDir
}

// Hash 返回当前快照内容哈希（无表时为空）。
func (m *Manager) Hash() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hash
}

// SetOrigin 设置集群通知来源标识。
func (m *Manager) SetOrigin(origin string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.origin = origin
}

// SetNotifier 在本地 Reload 成功后广播快照；nil 表示单体 / 不广播。
func (m *Manager) SetNotifier(n Notifier) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifier = n
}

// SetStore 在本地 Reload 成功后写入集群快照；nil 表示单体 / 不持久化。
func (m *Manager) SetStore(s SnapshotStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.store = s
}

// Summary 当前 Tables 摘要（无表时 nil）；含全局限额与 item_count。
func (m *Manager) Summary() map[string]int32 {
	t := m.Get()
	if t == nil {
		return nil
	}
	return t.Summary()
}

// Reload 从磁盘重新加载；解析或校验失败时保留旧表并返回 error。
// 成功后若已设置 Notifier，则广播同一份快照（广播失败不回滚本机已生效的表）。
func (m *Manager) Reload(ctx context.Context) error {
	return m.reload(ctx, notifyAlways)
}

func (m *Manager) reloadFromWatch(ctx context.Context) error {
	return m.reload(ctx, notifyIfChanged)
}

type notifyMode int

const (
	notifyAlways notifyMode = iota
	notifyIfChanged
)

func (m *Manager) reload(ctx context.Context, mode notifyMode) error {
	m.applyMu.Lock()
	files, err := readSnapshotFiles(m.dataDir)
	if err != nil {
		m.applyMu.Unlock()
		log.Printf("cfg reload failed (keeping previous): %v", err)
		return fmt.Errorf("cfg reload: %w", err)
	}
	tables, err := loadTablesFromFiles(files)
	if err != nil {
		m.applyMu.Unlock()
		log.Printf("cfg reload failed (keeping previous): %v", err)
		return fmt.Errorf("cfg reload: %w", err)
	}

	hash := hashFiles(files)
	m.mu.Lock()
	prev := m.hash
	store := m.store
	origin := m.origin
	m.mu.Unlock()

	skipNotify := mode == notifyIfChanged && prev == hash
	if store != nil && !skipNotify {
		snap := snapshotFromFiles(origin, files)
		if err := store.Put(ctx, snap); err != nil {
			m.applyMu.Unlock()
			log.Printf("cfg cluster persist failed (keeping previous): %v", err)
			return fmt.Errorf("cfg cluster persist: %w", err)
		}
	}

	m.mu.Lock()
	m.val.Store(tables)
	m.hash = hash
	notifier := m.notifier
	m.mu.Unlock()
	if prev != hash {
		m.applyGen.Add(1)
	}
	m.applyMu.Unlock()

	g := tables.TbGlobalConfig
	nItem := 0
	if tables.TbItem != nil {
		nItem = tables.TbItem.Len()
	}
	log.Printf("cfg loaded from %s (min_username=%d max_username=%d max_friends=%d max_lobby=%d items=%d hash=%s)",
		m.dataDir, g.MinUsernameLen, g.MaxUsernameLen, g.MaxFriends, g.MaxLobbyMembers, nItem, shortHash(hash))

	if notifier == nil || skipNotify {
		return nil
	}
	// 广播必须在 applyMu 之外：本机回环会同步调用 ApplyRemote。
	snap := snapshotFromFiles(origin, files)
	if err := notifier.Publish(ctx, snap); err != nil {
		log.Printf("cfg cluster notify failed (local tables already applied): %v", err)
		return fmt.Errorf("cfg cluster notify: %w", err)
	}
	return nil
}

// CatchUp 从集群存储拉取当前快照并应用。存储为空则保留本机磁盘表；
// 拉取或校验失败返回 error（fail-closed）。不写回存储、不向外广播。
func (m *Manager) CatchUp(ctx context.Context) error {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	if store == nil {
		return nil
	}
	const retries = 3
	for i := 0; i < retries; i++ {
		applied, err := m.catchUpOnce(ctx, store, false)
		if err != nil {
			return err
		}
		if applied {
			return nil
		}
	}
	// 并发热更未停：持锁再拉一次，避免过期 Get 盖掉更新的 NATS 快照。
	_, err := m.catchUpOnce(ctx, store, true)
	return err
}

// catchUpOnce 拉取并应用。applied=false 表示拉取期间本机表已变化，调用方应重试。
// holdLock 为 true 时在 Get 期间持有 applyMu。
func (m *Manager) catchUpOnce(ctx context.Context, store SnapshotStore, holdLock bool) (bool, error) {
	if holdLock {
		m.applyMu.Lock()
		defer m.applyMu.Unlock()
	}
	startGen := m.applyGen.Load()
	snap, found, err := store.Get(ctx)
	if err != nil {
		return false, fmt.Errorf("cfg catch-up: %w", err)
	}
	if !found {
		log.Printf("cfg catch-up: no cluster snapshot, keeping local tables hash=%s", shortHash(m.Hash()))
		return true, nil
	}
	if !holdLock {
		m.applyMu.Lock()
		defer m.applyMu.Unlock()
		if m.applyGen.Load() != startGen {
			log.Printf("cfg catch-up retry: snapshot changed during fetch hash=%s", shortHash(m.Hash()))
			return false, nil
		}
	}
	if err := m.applyRemote(snap); err != nil {
		return false, fmt.Errorf("cfg catch-up: %w", err)
	}
	return true, nil
}

// ApplyRemote 应用集群 peer 发来的快照。校验失败保留旧表；不向外再广播、不写回存储。
func (m *Manager) ApplyRemote(snap Snapshot) error {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	return m.applyRemote(snap)
}

func (m *Manager) applyRemote(snap Snapshot) error {
	files, err := filesFromSnapshot(snap)
	if err != nil {
		return fmt.Errorf("cfg remote: %w", err)
	}
	tables, err := loadTablesFromFiles(files)
	if err != nil {
		return fmt.Errorf("cfg remote: %w", err)
	}
	hash := hashFiles(files)

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hash == hash {
		return nil
	}
	if err := writeSnapshotFiles(m.dataDir, files); err != nil {
		log.Printf("cfg remote disk write failed (applying memory snapshot anyway): %v", err)
	}
	m.val.Store(tables)
	m.hash = hash
	m.applyGen.Add(1)
	g := tables.TbGlobalConfig
	nItem := 0
	if tables.TbItem != nil {
		nItem = tables.TbItem.Len()
	}
	from := snap.Origin
	if from == "" {
		from = "peer"
	}
	log.Printf("cfg applied cluster snapshot from %s (max_friends=%d max_lobby=%d items=%d hash=%s)",
		from, g.MaxFriends, g.MaxLobbyMembers, nItem, shortHash(hash))
	return nil
}

// StartWatch 监听 dataDir 下 JSON 变更并自动 Reload（去抖）。
// 可重复调用；第二次起为 no-op。停止用 StopWatch 或取消父 ctx。
func (m *Manager) StartWatch(parent context.Context) error {
	var startErr error
	m.watchOnce.Do(func() {
		watcher, err := fsnotify.NewWatcher()
		if err != nil {
			startErr = fmt.Errorf("cfg watch: %w", err)
			return
		}
		if err := watcher.Add(m.dataDir); err != nil {
			_ = watcher.Close()
			startErr = fmt.Errorf("cfg watch add %s: %w", m.dataDir, err)
			return
		}
		ctx, cancel := context.WithCancel(parent)
		m.watchStop.Store(&cancel)
		go m.watchLoop(ctx, watcher)
		log.Printf("cfg watch enabled on %s", m.dataDir)
	})
	return startErr
}

// StopWatch 停止文件监听（若已启动）。
func (m *Manager) StopWatch() {
	if p := m.watchStop.Swap(nil); p != nil && *p != nil {
		(*p)()
	}
}

func (m *Manager) watchLoop(ctx context.Context, watcher *fsnotify.Watcher) {
	defer watcher.Close()
	const debounce = 200 * time.Millisecond
	var debounceC <-chan time.Time
	var timer *time.Timer
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(debounce)
			debounceC = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(debounce)
		debounceC = timer.C
	}
	for {
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-debounceC:
			debounceC = nil
			if err := m.reloadFromWatch(ctx); err != nil {
				log.Printf("cfg watch reload: %v", err)
			}
		case ev, ok := <-watcher.Events:
			if !ok {
				return
			}
			if isJSONWrite(ev) {
				arm()
			}
		case err, ok := <-watcher.Errors:
			if !ok {
				return
			}
			log.Printf("cfg watch error: %v", err)
		}
	}
}

func shortHash(h string) string {
	if len(h) <= 12 {
		return h
	}
	return h[:12]
}

func isJSONWrite(ev fsnotify.Event) bool {
	if filepath.Ext(ev.Name) != ".json" {
		return false
	}
	return ev.Has(fsnotify.Write) || ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename)
}
