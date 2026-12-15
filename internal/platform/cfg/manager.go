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

// Summary 当前 Tables 摘要（无表时 nil）；含全局限额与 item_count。
func (m *Manager) Summary() map[string]int32 {
	t := m.Get()
	if t == nil {
		return nil
	}
	return t.Summary()
}

// Reload 从磁盘重新加载；解析或校验失败时保留旧表并返回 error。
func (m *Manager) Reload(ctx context.Context) error {
	_ = ctx
	tables, err := gencfg.NewTables(m.dataDir)
	if err != nil {
		log.Printf("cfg reload failed (keeping previous): %v", err)
		return fmt.Errorf("cfg reload: %w", err)
	}
	m.val.Store(tables)
	g := tables.TbGlobalConfig
	nItem := 0
	if tables.TbItem != nil {
		nItem = tables.TbItem.Len()
	}
	log.Printf("cfg loaded from %s (min_username=%d max_username=%d max_friends=%d max_lobby=%d items=%d)",
		m.dataDir, g.MinUsernameLen, g.MaxUsernameLen, g.MaxFriends, g.MaxLobbyMembers, nItem)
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
			if err := m.Reload(ctx); err != nil {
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

func isJSONWrite(ev fsnotify.Event) bool {
	if filepath.Ext(ev.Name) != ".json" {
		return false
	}
	return ev.Has(fsnotify.Write) || ev.Has(fsnotify.Create) || ev.Has(fsnotify.Rename)
}
