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
	"github.com/JINLINBI/pitaya-server/internal/obs"
	"github.com/fsnotify/fsnotify"
)

// Manager 原子持有 Luban Tables，支持热重载。
// Reload 失败时保留旧表（fail-closed）；成功才 Store。
type Manager struct {
	dataDir string
	opts    []gencfg.LoadOption
	val     atomic.Pointer[gencfg.Tables]

	mu       sync.Mutex
	applyMu  sync.Mutex // 串行化 Reload / CatchUp / ApplyRemote
	applyGen atomic.Uint64
	storeRev    atomic.Int64
	diskPending atomic.Bool
	hash        string
	origin   string
	notifier Notifier
	store    SnapshotStore

	// pendingDisk 是已在内存生效、但尚未完整落盘的远端快照文件；nil 表示磁盘已同步。
	// 仅在持有 applyMu 时读写。
	pendingDisk map[string][]byte

	watchOnce sync.Once
	watchStop atomic.Pointer[context.CancelFunc]
}

// NewManager 加载并返回配置管理器。opts 对启动、Reload 与集群快照一律生效。
func NewManager(dataDir string, opts ...gencfg.LoadOption) (*Manager, error) {
	m := &Manager{dataDir: dataDir, opts: opts}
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

// CfgOps 是配置子系统的运维快照（GET /admin/ops）。
type CfgOps struct {
	Hash         string `json:"hash"`
	DiskPending  bool   `json:"disk_pending"`
	PendingFiles int    `json:"pending_files,omitempty"`
}

// OpsState 返回配置哈希与磁盘是否落后于内存快照。
func (m *Manager) OpsState() CfgOps {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	pending := m.diskPending.Load()
	n := 0
	if m.pendingDisk != nil {
		n = len(m.pendingDisk)
	}
	hash := m.hash
	return CfgOps{Hash: hash, DiskPending: pending, PendingFiles: n}
}

// DiskPending 供 Prometheus 等轻量探测；true 表示内存快照尚未完整落盘。
func (m *Manager) DiskPending() bool {
	return m.diskPending.Load()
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
// 远端快照尚未落盘时先补写并返回 error，不写存储、不广播；补写成功后需重新修改再 Reload。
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
	// watch 触发时不在这里补写：补写本身会产生文件事件，持续失败会反复触发。
	repaired, err := m.ensureDiskSyncedLocked(mode == notifyAlways)
	if err != nil {
		m.applyMu.Unlock()
		log.Printf("cfg reload failed (keeping previous): %v", err)
		return fmt.Errorf("cfg reload: %w", err)
	}
	if repaired {
		// 补写已覆盖磁盘上的本地改动，不能当作这次 Reload 成功发布。
		m.applyMu.Unlock()
		err := fmt.Errorf("cfg reload: disk was out of date and has been repaired to the applied snapshot hash=%s; nothing was published, reapply your change and reload again", shortHash(m.Hash()))
		log.Printf("%v", err)
		return err
	}
	files, err := readSnapshotFiles(m.dataDir)
	if err != nil {
		m.applyMu.Unlock()
		log.Printf("cfg reload failed (keeping previous): %v", err)
		return fmt.Errorf("cfg reload: %w", err)
	}
	tables, err := gencfg.NewTablesFromFiles(files, m.opts...)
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
		m.noteStoreRev(ctx, store)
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
// 仅应用存储中更新的修订，避免把过期 Get 盖到更新的本机表上。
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

// SeedIfEmpty 在集群存储尚无快照时写入本机已校验表。
// 若写入期间出现更新快照，只应用存储中的当前修订，不把过期种子盖回去。
// 不向外广播。存储已有快照时改为 CatchUp 应用（不覆盖）。
func (m *Manager) SeedIfEmpty(ctx context.Context) error {
	m.mu.Lock()
	store := m.store
	origin := m.origin
	m.mu.Unlock()
	if store == nil {
		return nil
	}

	m.applyMu.Lock()
	defer m.applyMu.Unlock()

	snap, found, rev, err := getStoreSnapshot(ctx, store)
	if err != nil {
		return fmt.Errorf("cfg seed: %w", err)
	}
	if found {
		if err := m.applyStoredLocked(snap, rev); err != nil {
			return fmt.Errorf("cfg seed: %w", err)
		}
		return nil
	}

	if _, err := m.ensureDiskSyncedLocked(true); err != nil {
		log.Printf("cfg seed failed: %v", err)
		return fmt.Errorf("cfg seed: %w", err)
	}
	files, err := readSnapshotFiles(m.dataDir)
	if err != nil {
		return fmt.Errorf("cfg seed: %w", err)
	}
	if _, err := gencfg.NewTablesFromFiles(files, m.opts...); err != nil {
		return fmt.Errorf("cfg seed: %w", err)
	}
	local := snapshotFromFiles(origin, files)

	written := false
	if cs, ok := store.(ConditionalStore); ok {
		written, err = cs.PutIfAbsent(ctx, local)
		if err != nil {
			return fmt.Errorf("cfg seed persist: %w", err)
		}
	} else {
		if err := store.Put(ctx, local); err != nil {
			return fmt.Errorf("cfg seed persist: %w", err)
		}
		written = true
	}
	if written {
		m.noteStoreRevLocked(ctx, store)
		log.Printf("cfg seeded cluster snapshot hash=%s", shortHash(local.Hash))
		return nil
	}

	snap, found, rev, err = getStoreSnapshot(ctx, store)
	if err != nil {
		return fmt.Errorf("cfg seed: %w", err)
	}
	if !found {
		return fmt.Errorf("cfg seed: snapshot missing after lost race")
	}
	if err := m.applyStoredLocked(snap, rev); err != nil {
		return fmt.Errorf("cfg seed: %w", err)
	}
	return nil
}

// catchUpOnce 拉取并应用。applied=false 表示拉取期间本机表已变化，调用方应重试。
// holdLock 为 true 时在 Get 期间持有 applyMu。
func (m *Manager) catchUpOnce(ctx context.Context, store SnapshotStore, holdLock bool) (bool, error) {
	if holdLock {
		m.applyMu.Lock()
		defer m.applyMu.Unlock()
	}
	startGen := m.applyGen.Load()
	snap, found, rev, err := getStoreSnapshot(ctx, store)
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
	if err := m.applyStoredLocked(snap, rev); err != nil {
		return false, fmt.Errorf("cfg catch-up: %w", err)
	}
	return true, nil
}

func (m *Manager) applyStoredLocked(snap Snapshot, rev int64) error {
	if rev > 0 {
		last := m.storeRev.Load()
		if last > 0 && rev < last {
			log.Printf("cfg skip stale cluster snapshot rev=%d last=%d hash=%s", rev, last, shortHash(snap.Hash))
			return nil
		}
	}
	if err := m.applyRemote(snap); err != nil {
		return err
	}
	if rev > m.storeRev.Load() {
		m.storeRev.Store(rev)
	}
	return nil
}

type revisionStore interface {
	GetWithRevision(ctx context.Context) (Snapshot, bool, int64, error)
}

func getStoreSnapshot(ctx context.Context, store SnapshotStore) (Snapshot, bool, int64, error) {
	if rs, ok := store.(revisionStore); ok {
		return rs.GetWithRevision(ctx)
	}
	snap, found, err := store.Get(ctx)
	return snap, found, 0, err
}

func (m *Manager) noteStoreRev(ctx context.Context, store SnapshotStore) {
	m.noteStoreRevLocked(ctx, store)
}

func (m *Manager) noteStoreRevLocked(ctx context.Context, store SnapshotStore) {
	_, found, rev, err := getStoreSnapshot(ctx, store)
	if err != nil || !found || rev <= 0 {
		return
	}
	if rev > m.storeRev.Load() {
		m.storeRev.Store(rev)
	}
}

// ApplyRemote 应用集群 peer 发来的快照。校验失败保留旧表与本地文件；
// 成功后本机 JSON 与快照一致（多余 *.json 删除）。不向外再广播、不写回存储。
// 落盘失败时仍切换内存表以保持集群一致，并记下待补写快照；同 hash 的后续应用会重试落盘。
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
	tables, err := gencfg.NewTablesFromFiles(files, m.opts...)
	if err != nil {
		return fmt.Errorf("cfg remote: %w", err)
	}
	hash := hashFiles(files)

	m.mu.Lock()
	defer m.mu.Unlock()
	same := m.hash == hash
	if !same || m.pendingDisk != nil {
		_ = m.syncDiskLocked(files, hash)
	} else if err := pruneSnapshotFiles(m.dataDir, files); err != nil {
		// 内存哈希已与快照一致时仍清多余 JSON，避免后续本地 Reload 把残留写回 etcd。
		log.Printf("cfg remote leftover prune failed: %v", err)
	}
	if same {
		return nil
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

// syncDiskLocked 把快照完整写入 dataDir。失败时记下待补写快照，成功时清除。
func (m *Manager) setDiskPendingLocked(pending bool) {
	if pending {
		m.diskPending.Store(true)
	} else {
		m.diskPending.Store(false)
	}
	obs.SetCfgDiskPending(m.diskPending.Load())
}

func (m *Manager) syncDiskLocked(files map[string][]byte, hash string) error {
	if m.pendingDisk != nil && m.diskMatches(hash) {
		m.pendingDisk = nil
		m.setDiskPendingLocked(false)
		log.Printf("cfg remote disk sync recovered hash=%s", shortHash(hash))
		return nil
	}
	if err := writeSnapshotFiles(m.dataDir, files); err != nil {
		m.pendingDisk = files
		m.setDiskPendingLocked(true)
		// 快照文件未全部落盘时不删本地 JSON，避免磁盘比上一份还残缺。
		log.Printf("cfg remote disk write failed (memory snapshot applied, disk marked out of date) hash=%s: %v", shortHash(hash), err)
		return err
	}
	if err := pruneSnapshotFiles(m.dataDir, files); err != nil {
		m.pendingDisk = files
		m.setDiskPendingLocked(true)
		log.Printf("cfg remote leftover prune failed (memory snapshot applied, disk marked out of date) hash=%s: %v", shortHash(hash), err)
		return err
	}
	if m.pendingDisk != nil {
		m.pendingDisk = nil
		m.setDiskPendingLocked(false)
		log.Printf("cfg remote disk sync recovered hash=%s", shortHash(hash))
	}
	m.setDiskPendingLocked(false)
	return nil
}

// ensureDiskSyncedLocked 确认磁盘已追上内存中的远端快照，之后才能读取磁盘对外发布。
// repair 为 true 时补写待落盘快照；repaired 表示本次确实重写了磁盘。
func (m *Manager) ensureDiskSyncedLocked(repair bool) (repaired bool, err error) {
	if m.pendingDisk == nil {
		return false, nil
	}
	hash := hashFiles(m.pendingDisk)
	if m.diskMatches(hash) {
		m.pendingDisk = nil
		m.setDiskPendingLocked(false)
		log.Printf("cfg remote disk sync recovered hash=%s", shortHash(hash))
		return false, nil
	}
	if !repair {
		return false, fmt.Errorf("disk out of date with applied snapshot hash=%s", shortHash(hash))
	}
	if err := m.syncDiskLocked(m.pendingDisk, hash); err != nil {
		return false, fmt.Errorf("disk out of date with applied snapshot hash=%s: %w", shortHash(hash), err)
	}
	return true, nil
}

func (m *Manager) diskMatches(hash string) bool {
	disk, err := readSnapshotFiles(m.dataDir)
	return err == nil && hashFiles(disk) == hash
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
