package bootstrap

import (
	"context"
	"fmt"
	"os"
	"strings"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	"github.com/JINLINBI/pitaya-server/internal/domain/account"
	// scaffold:domain-imports:begin
	"github.com/JINLINBI/pitaya-server/internal/domain/friends"
	"github.com/JINLINBI/pitaya-server/internal/domain/inventory"
	"github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/domain/party"
	"github.com/JINLINBI/pitaya-server/internal/domain/roominvite"
	"github.com/JINLINBI/pitaya-server/internal/domain/shop"
	// scaffold:domain-imports:end
	"github.com/JINLINBI/pitaya-server/internal/modules"
	"github.com/JINLINBI/pitaya-server/internal/platform/auth"
	cfgmgr "github.com/JINLINBI/pitaya-server/internal/platform/cfg"
	"github.com/JINLINBI/pitaya-server/internal/platform/db"
	"github.com/JINLINBI/pitaya-server/internal/platform/env"
	"github.com/JINLINBI/pitaya-server/internal/platform/ratelimit"
	"github.com/JINLINBI/pitaya-server/internal/servertypes"
	"github.com/JINLINBI/pitaya-server/internal/store"
	"gorm.io/gorm"
)

// Platform 各服务共享的平台依赖。
type Platform struct {
	Settings env.Settings
	Cfg      *cfgmgr.Manager
	JWT      *auth.JWT
	DB       *gorm.DB
	// Accounts 只在持有玩家账户的进程（monolith / standalone / account）上创建。
	Accounts *account.Service
	Modules  *modules.Set
	// scaffold:services:begin
	Mailbox     *mailbox.Service
	Friends     *friends.Service
	Inventory   *inventory.Service
	Shop        *shop.Service
	RoomInvites *roominvite.Service
	Parties     *party.Service
	// scaffold:services:end
	RegisterLimit *ratelimit.Limiter
	LoginLimit    *ratelimit.Limiter
	ChatLimit     *ratelimit.Limiter
	cfgSync       *cfgmgr.ClusterSync
}

// Close 释放集群配置同步（NATS / etcd 快照客户端与 watch）。
func (p *Platform) Close() {
	if p == nil {
		return
	}
	if p.Cfg != nil {
		p.Cfg.StopWatch()
	}
	if p.cfgSync != nil {
		_ = p.cfgSync.Close()
		p.cfgSync = nil
	}
}

// Init 按进程类型初始化平台组件。
// mods 为 nil 时按全部模块开启处理（与缺省配置一致）。
func Init(serverType string, cluster bool, mods *modules.Set) (*Platform, error) {
	settings := env.Load()
	if err := settings.Validate(cluster); err != nil {
		return nil, err
	}
	if mods == nil {
		mods = modules.AllOn()
	}
	if err := mods.Validate(); err != nil {
		return nil, err
	}
	needDB := env.NeedDB(serverType)

	// 已关闭模块的配置表允许缺失；开启模块缺表时拒绝加载。
	var disabled []string
	for _, spec := range modules.Catalog() {
		if !mods.Enabled(spec.Name) {
			disabled = append(disabled, spec.Name)
		}
	}
	cfg, err := cfgmgr.NewManager(settings.LubanDataDir, gencfg.AllowMissingModuleTables(disabled...))
	if err != nil {
		return nil, fmt.Errorf("cfg: %w", err)
	}
	p := &Platform{
		Settings:      settings,
		Cfg:           cfg,
		JWT:           auth.NewJWT(settings.AuthJWTSecret, 0),
		Modules:       mods,
		RegisterLimit: ratelimit.New(settings.RateLimitRegister, settings.RateLimitWindow),
		LoginLimit:    ratelimit.New(settings.RateLimitLogin, settings.RateLimitWindow),
		ChatLimit:     ratelimit.New(settings.RateLimitChat, settings.RateLimitWindow),
	}
	if cluster {
		sync, err := cfgmgr.StartClusterSync(
			cfg,
			strings.TrimSpace(os.Getenv("PITAYA_NATS_URL")),
			cfgmgr.ResolveOrigin(serverType),
			splitCSV(os.Getenv("PITAYA_ETCD_ENDPOINTS")),
		)
		if err != nil {
			return nil, fmt.Errorf("cfg cluster sync: %w", err)
		}
		p.cfgSync = sync
	}
	if settings.CfgWatch {
		if err := cfg.StartWatch(context.Background()); err != nil {
			return nil, fmt.Errorf("cfg watch: %w", err)
		}
	}
	if needDB {
		if err := p.openDB(serverType); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// openDB 打开数据库并装配领域服务。
func (p *Platform) openDB(serverType string) error {
	cfg := p.Cfg
	st, err := store.Open(db.ConfigFromEnv(p.Settings))
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	p.DB = st.DB
	if servertypes.HostsAccounts(serverType) {
		p.Accounts = account.NewService(st.Accounts, p.JWT, cfg.Get)
	}
	// scaffold:new-service:begin
	if p.ModuleOn("friends") {
		p.Friends = friends.NewService(st.Friends, cfg.Get)
	}
	if p.ModuleOn("inventory") {
		p.Inventory = inventory.NewService(st.Inventory, cfg.Get)
	}
	if p.ModuleOn("mailbox") {
		p.Mailbox = mailbox.NewService(st.Mailbox, cfg.Get, p.Inventory, p.Friends)
	}
	if p.ModuleOn("shop") {
		p.Shop = shop.NewService(st.Shop, cfg.Get, p.Inventory)
	}
	if p.ModuleOn("roominvite") {
		p.RoomInvites = roominvite.NewService(st.RoomInvites, p.Friends)
	}
	if p.ModuleOn("party") {
		p.Parties = party.NewService(st.Parties, cfg.Get)
	}
	// scaffold:new-service:end
	return nil
}

// ModuleOn 模块是否开启。Platform 或 Modules 为 nil 时按缺省全部开启。
func (p *Platform) ModuleOn(name string) bool {
	if p == nil || p.Modules == nil {
		return modules.AllOn().Enabled(name)
	}
	return p.Modules.Enabled(name)
}

func splitCSV(s string) []string {
	raw := strings.Split(s, ",")
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
