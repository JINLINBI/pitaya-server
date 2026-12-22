package serverwire

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/viper"
	"github.com/topfreegames/pitaya/v3/pkg/config"
)

// DefaultPitayaConfigPath 仓库内 Pitaya YAML 默认路径。
const DefaultPitayaConfigPath = "configs/pitaya.yaml"

// ResolvePitayaConfigPath 优先级：显式 path > PITAYA_CONFIG > 默认文件。
func ResolvePitayaConfigPath(explicit string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("PITAYA_CONFIG")); v != "" {
		return v
	}
	return DefaultPitayaConfigPath
}

// LoadPitayaConfig 以 Pitaya 内置默认为底，再用 YAML 覆盖。
// 文件不存在时返回内置默认（容器未打包 YAML 时仍可依赖环境变量）。
// 文件存在但无法解析则失败。
func LoadPitayaConfig(path string) (*config.PitayaConfig, error) {
	cfg := config.NewDefaultPitayaConfig()
	path = strings.TrimSpace(path)
	if path == "" {
		path = ResolvePitayaConfigPath("")
	}
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, fmt.Errorf("pitaya config %s: %w", path, err)
	}
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("read pitaya config %s: %w", path, err)
	}
	c := config.NewConfig(v)
	if err := c.UnmarshalKey("pitaya", cfg); err != nil {
		return nil, fmt.Errorf("parse pitaya config %s: %w", path, err)
	}
	syncGroupsEtcdFromSD(cfg)
	return cfg, nil
}

// ApplyDrain 打开 Pitaya SIGTERM session drain，超时与 DRAIN_TIMEOUT 对齐。
// 镜像未打包 YAML 时也必须开启，否则 SIGTERM 会立刻退出。
func ApplyDrain(cfg *config.PitayaConfig, timeout time.Duration) {
	if cfg == nil {
		return
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	cfg.Session.Drain.Enabled = true
	cfg.Session.Drain.Timeout = timeout
	if cfg.Session.Drain.Period <= 0 || cfg.Session.Drain.Period > time.Second {
		cfg.Session.Drain.Period = 200 * time.Millisecond
	}
}

// syncGroupsEtcdFromSD 让 Groups 与 SD 使用同一组 etcd endpoints（YAML 只写了 cluster.sd 时）。
func syncGroupsEtcdFromSD(cfg *config.PitayaConfig) {
	if cfg == nil {
		return
	}
	if len(cfg.Cluster.SD.Etcd.Endpoints) == 0 {
		return
	}
	cfg.Groups.Etcd.Endpoints = append([]string(nil), cfg.Cluster.SD.Etcd.Endpoints...)
}
