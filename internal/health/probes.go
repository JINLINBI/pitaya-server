package health

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	clientv3 "go.etcd.io/etcd/client/v3"
	"gorm.io/gorm"
)

const probeTimeout = 2 * time.Second

// ClusterProbes 复用 etcd / NATS 连接做 /readyz，避免每次探测新建一对连接。
type ClusterProbes struct {
	mu        sync.Mutex
	endpoints []string
	natsURL   string
	etcd      *clientv3.Client
	nats      *nats.Conn
	closed    bool
}

// ChecksFor 按进程角色组装就绪探测：集群查 etcd/NATS；NeedDB 时 ping 库。
// 集群路径每次探测使用短连接；进程内复用请用 OpenClusterProbes。
func ChecksFor(cluster, needDB bool, gdb *gorm.DB) []Check {
	var checks []Check
	if cluster {
		endpoints := splitCSV(os.Getenv("PITAYA_ETCD_ENDPOINTS"))
		natsURL := strings.TrimSpace(os.Getenv("PITAYA_NATS_URL"))
		checks = append(checks,
			Check{Name: "etcd", Fn: func(ctx context.Context) error {
				return PingEtcd(ctx, endpoints)
			}},
			Check{Name: "nats", Fn: func(ctx context.Context) error {
				return PingNATS(ctx, natsURL)
			}},
		)
	}
	return append(checks, dbChecks(needDB, gdb)...)
}

// OpenClusterProbes 创建可复用的集群探测客户端。连接失败不阻止进程启动，/readyz 会报错。
func OpenClusterProbes(endpoints []string, natsURL string) *ClusterProbes {
	p := &ClusterProbes{
		endpoints: append([]string(nil), endpoints...),
		natsURL:   strings.TrimSpace(natsURL),
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensureLocked()
	return p
}

// Checks 返回复用本对象连接的就绪探测。
func (p *ClusterProbes) Checks(needDB bool, gdb *gorm.DB) []Check {
	checks := []Check{
		{Name: "etcd", Fn: func(ctx context.Context) error {
			return p.PingEtcd(ctx)
		}},
		{Name: "nats", Fn: func(ctx context.Context) error {
			return p.PingNATS(ctx)
		}},
	}
	return append(checks, dbChecks(needDB, gdb)...)
}

// Close 关闭复用的 etcd 客户端与 NATS 连接。
func (p *ClusterProbes) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	var first error
	if p.nats != nil {
		p.nats.Close()
		p.nats = nil
	}
	if p.etcd != nil {
		if err := p.etcd.Close(); err != nil && first == nil {
			first = err
		}
		p.etcd = nil
	}
	return first
}

// PingEtcd 用复用客户端对第一个 endpoint 做 Status。
func (p *ClusterProbes) PingEtcd(ctx context.Context) error {
	if p == nil {
		return fmt.Errorf("etcd probes closed")
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("etcd probes closed")
	}
	p.ensureLocked()
	cli := p.etcd
	endpoints := append([]string(nil), p.endpoints...)
	p.mu.Unlock()
	if len(endpoints) == 0 {
		return fmt.Errorf("etcd endpoints empty")
	}
	if cli == nil {
		return fmt.Errorf("etcd client unavailable")
	}
	ctx, cancel := withProbeTimeout(ctx)
	defer cancel()
	if _, err := cli.Status(ctx, endpoints[0]); err != nil {
		return fmt.Errorf("etcd status: %w", err)
	}
	return nil
}

// PingNATS 用复用连接检查总线是否可达。
func (p *ClusterProbes) PingNATS(ctx context.Context) error {
	if p == nil {
		return fmt.Errorf("nats probes closed")
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("nats probes closed")
	}
	p.ensureLocked()
	nc := p.nats
	url := p.natsURL
	p.mu.Unlock()
	if url == "" {
		return fmt.Errorf("nats url empty")
	}
	if nc == nil {
		return fmt.Errorf("nats connect failed")
	}
	if !nc.IsConnected() {
		deadline := probeTimeout
		if d, ok := ctx.Deadline(); ok {
			if remain := time.Until(d); remain > 0 && remain < deadline {
				deadline = remain
			}
		}
		waitCtx, cancel := context.WithTimeout(ctx, deadline)
		defer cancel()
		if err := waitNATSConnected(waitCtx, nc); err != nil {
			return err
		}
	}
	return nil
}

func (p *ClusterProbes) ensureLocked() {
	if p.closed {
		return
	}
	if p.etcd == nil && len(p.endpoints) > 0 {
		cli, err := clientv3.New(clientv3.Config{
			Endpoints:   p.endpoints,
			DialTimeout: probeTimeout,
		})
		if err == nil {
			p.etcd = cli
		}
	}
	if p.nats == nil && p.natsURL != "" {
		nc, err := nats.Connect(p.natsURL,
			nats.Timeout(probeTimeout),
			nats.MaxReconnects(-1),
			nats.RetryOnFailedConnect(true),
			nats.Name("pitaya-readyz"),
		)
		if err == nil {
			p.nats = nc
		}
	}
}

func waitNATSConnected(ctx context.Context, nc *nats.Conn) error {
	t := time.NewTicker(20 * time.Millisecond)
	defer t.Stop()
	for {
		if nc.IsConnected() {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("nats not connected")
		case <-t.C:
		}
	}
}

// PingEtcd 对第一个 endpoint 做 Status；失败视为集群不可达。单测 / 一次性探测用。
func PingEtcd(ctx context.Context, endpoints []string) error {
	p := OpenClusterProbes(endpoints, "")
	defer p.Close()
	return p.PingEtcd(ctx)
}

// PingNATS 短连接探测；失败视为 RPC / 推送总线不可达。单测 / 一次性探测用。
func PingNATS(ctx context.Context, url string) error {
	p := OpenClusterProbes(nil, url)
	defer p.Close()
	return p.PingNATS(ctx)
}

// PingDB 对底层 sql.DB 做 Ping。
func PingDB(ctx context.Context, gdb *gorm.DB) error {
	if gdb == nil {
		return fmt.Errorf("db not open")
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return fmt.Errorf("db handle: %w", err)
	}
	ctx, cancel := withProbeTimeout(ctx)
	defer cancel()
	if err := sqlDB.PingContext(ctx); err != nil {
		return fmt.Errorf("db ping: %w", err)
	}
	return nil
}

func dbChecks(needDB bool, gdb *gorm.DB) []Check {
	if !needDB {
		return nil
	}
	return []Check{{Name: "db", Fn: func(ctx context.Context) error {
		return PingDB(ctx, gdb)
	}}}
}

func withProbeTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, probeTimeout)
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
