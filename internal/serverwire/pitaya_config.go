package serverwire

import (
	"fmt"
	"os"
	"strings"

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
