package serverwire

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/topfreegames/pitaya/v3/pkg/config"
)

func TestLoadPitayaConfigMissingUsesDefaults(t *testing.T) {
	cfg, err := LoadPitayaConfig(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	def := config.NewDefaultPitayaConfig()
	if cfg.Heartbeat.Interval != def.Heartbeat.Interval {
		t.Fatalf("heartbeat=%s want %s", cfg.Heartbeat.Interval, def.Heartbeat.Interval)
	}
	if len(cfg.Cluster.SD.Etcd.Endpoints) == 0 || cfg.Cluster.SD.Etcd.Endpoints[0] != "localhost:2379" {
		t.Fatalf("default etcd: %v", cfg.Cluster.SD.Etcd.Endpoints)
	}
}

func TestLoadPitayaConfigYAMLOverridesDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pitaya.yaml")
	raw := `
pitaya:
  heartbeat:
    interval: 7s
  cluster:
    sd:
      etcd:
        endpoints:
          - etcd.internal:2379
    rpc:
      client:
        nats:
          connect: nats://nats.internal:4222
      server:
        nats:
          connect: nats://nats.internal:4222
`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadPitayaConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Heartbeat.Interval != 7*time.Second {
		t.Fatalf("heartbeat=%s", cfg.Heartbeat.Interval)
	}
	if len(cfg.Cluster.SD.Etcd.Endpoints) != 1 || cfg.Cluster.SD.Etcd.Endpoints[0] != "etcd.internal:2379" {
		t.Fatalf("etcd: %v", cfg.Cluster.SD.Etcd.Endpoints)
	}
	if cfg.Cluster.RPC.Client.Nats.Connect != "nats://nats.internal:4222" {
		t.Fatalf("nats client: %s", cfg.Cluster.RPC.Client.Nats.Connect)
	}
	if len(cfg.Groups.Etcd.Endpoints) != 1 || cfg.Groups.Etcd.Endpoints[0] != "etcd.internal:2379" {
		t.Fatalf("groups etcd: %v", cfg.Groups.Etcd.Endpoints)
	}
}

func TestLoadPitayaConfigInvalidYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(path, []byte("pitaya: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPitayaConfig(path); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestApplyClusterEnvOverridesYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pitaya.yaml")
	raw := `
pitaya:
  cluster:
    sd:
      etcd:
        endpoints:
          - yaml-etcd:2379
    rpc:
      client:
        nats:
          connect: nats://yaml-nats:4222
      server:
        nats:
          connect: nats://yaml-nats:4222
`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadPitayaConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PITAYA_ETCD_ENDPOINTS", "env-etcd:2379")
	t.Setenv("PITAYA_NATS_URL", "nats://env-nats:4222")
	ApplyClusterEnv(cfg)
	if cfg.Cluster.SD.Etcd.Endpoints[0] != "env-etcd:2379" {
		t.Fatalf("env should override yaml etcd: %v", cfg.Cluster.SD.Etcd.Endpoints)
	}
	if cfg.Groups.Etcd.Endpoints[0] != "env-etcd:2379" {
		t.Fatalf("env should override groups etcd: %v", cfg.Groups.Etcd.Endpoints)
	}
	if cfg.Cluster.RPC.Client.Nats.Connect != "nats://env-nats:4222" {
		t.Fatalf("env should override yaml nats: %s", cfg.Cluster.RPC.Client.Nats.Connect)
	}
}

func TestApplyDrainEnablesAndSetsTimeout(t *testing.T) {
	cfg := config.NewDefaultPitayaConfig()
	if cfg.Session.Drain.Enabled {
		t.Fatal("default drain should be off")
	}
	ApplyDrain(cfg, 8*time.Second)
	if !cfg.Session.Drain.Enabled {
		t.Fatal("drain should be enabled")
	}
	if cfg.Session.Drain.Timeout != 8*time.Second {
		t.Fatalf("timeout=%s", cfg.Session.Drain.Timeout)
	}
	if cfg.Session.Drain.Period != 200*time.Millisecond {
		t.Fatalf("period=%s", cfg.Session.Drain.Period)
	}
}

func TestResolvePitayaConfigPath(t *testing.T) {
	t.Setenv("PITAYA_CONFIG", "")
	if got := ResolvePitayaConfigPath(""); got != DefaultPitayaConfigPath {
		t.Fatalf("default path: %s", got)
	}
	t.Setenv("PITAYA_CONFIG", "from-env.yaml")
	if got := ResolvePitayaConfigPath(""); got != "from-env.yaml" {
		t.Fatalf("env path: %s", got)
	}
	if got := ResolvePitayaConfigPath("flag.yaml"); got != "flag.yaml" {
		t.Fatalf("flag path: %s", got)
	}
}
