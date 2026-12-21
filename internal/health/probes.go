package health

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
	clientv3 "go.etcd.io/etcd/client/v3"
	"gorm.io/gorm"
)

const probeTimeout = 2 * time.Second

// ChecksFor 按进程角色组装就绪探测：集群查 etcd/NATS；NeedDB 时 ping 库。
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
	if needDB {
		checks = append(checks, Check{Name: "db", Fn: func(ctx context.Context) error {
			return PingDB(ctx, gdb)
		}})
	}
	return checks
}

// PingEtcd 对第一个 endpoint 做 Status；失败视为集群不可达。
func PingEtcd(ctx context.Context, endpoints []string) error {
	if len(endpoints) == 0 {
		return fmt.Errorf("etcd endpoints empty")
	}
	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   endpoints,
		DialTimeout: probeTimeout,
	})
	if err != nil {
		return fmt.Errorf("etcd dial: %w", err)
	}
	defer cli.Close()

	ctx, cancel := withProbeTimeout(ctx)
	defer cancel()
	if _, err := cli.Status(ctx, endpoints[0]); err != nil {
		return fmt.Errorf("etcd status: %w", err)
	}
	return nil
}

// PingNATS 短连接探测；失败视为 RPC / 推送总线不可达。
func PingNATS(ctx context.Context, url string) error {
	url = strings.TrimSpace(url)
	if url == "" {
		return fmt.Errorf("nats url empty")
	}
	deadline := probeTimeout
	if d, ok := ctx.Deadline(); ok {
		if remain := time.Until(d); remain > 0 && remain < deadline {
			deadline = remain
		}
	}
	nc, err := nats.Connect(url,
		nats.Timeout(deadline),
		nats.NoReconnect(),
		nats.Name("pitaya-readyz"),
	)
	if err != nil {
		return fmt.Errorf("nats connect: %w", err)
	}
	defer nc.Close()
	if !nc.IsConnected() {
		return fmt.Errorf("nats not connected")
	}
	return nil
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
