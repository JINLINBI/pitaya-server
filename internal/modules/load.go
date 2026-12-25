package modules

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/serverwire"
	"github.com/spf13/viper"
)

const envPrefix = "PITAYA_MODULE_"

// Load 从运行时 YAML 与环境变量解析模块开关。
// 配置缺失时全部开启。未知模块名、非法开关值、依赖不一致均 fail-closed。
// path 为空时按 PITAYA_CONFIG / configs/pitaya.yaml 解析。
func Load(path string) (*Set, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		path = serverwire.ResolvePitayaConfigPath("")
	}
	s := AllOn()
	if err := applyYAML(s, path); err != nil {
		return nil, err
	}
	if err := applyEnv(s); err != nil {
		return nil, err
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	return s, nil
}

func applyYAML(s *Set, path string) error {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("module config %s: %w", path, err)
	}
	v := viper.New()
	v.SetConfigFile(path)
	if err := v.ReadInConfig(); err != nil {
		return fmt.Errorf("read module config %s: %w", path, err)
	}
	if !v.IsSet("modules") {
		return nil
	}
	raw := v.Get("modules")
	m, ok := raw.(map[string]any)
	if !ok {
		// viper 可能给出 map[string]interface{} 以外的嵌套类型
		if alt := v.GetStringMap("modules"); len(alt) > 0 || isEmptyMap(raw) {
			m = alt
		} else {
			return fmt.Errorf("invalid module config:\n  - modules must be a map of name to bool")
		}
	}
	var unknown []string
	var bad []string
	for key, val := range m {
		name := normalize(key)
		if name == "" {
			unknown = append(unknown, key)
			continue
		}
		if AlwaysOn(name) {
			unknown = append(unknown, name+" (always on, not switchable)")
			continue
		}
		if !Known(name) {
			unknown = append(unknown, name)
			continue
		}
		on, err := parseSwitch(val)
		if err != nil {
			bad = append(bad, fmt.Sprintf("modules.%s: %v", name, err))
			continue
		}
		s.enabled[name] = on
	}
	if len(unknown) == 0 && len(bad) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("invalid module config:")
	for _, name := range unknown {
		b.WriteString("\n  - unknown module ")
		b.WriteString(name)
	}
	for _, e := range bad {
		b.WriteString("\n  - ")
		b.WriteString(e)
	}
	return fmt.Errorf("%s", b.String())
}

func isEmptyMap(raw any) bool {
	switch m := raw.(type) {
	case map[string]any:
		return len(m) == 0
	case map[any]any:
		return len(m) == 0
	default:
		return false
	}
}

func applyEnv(s *Set) error {
	var unknown []string
	var bad []string
	for _, kv := range os.Environ() {
		key, val, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if !strings.HasPrefix(key, envPrefix) {
			continue
		}
		name := envNameToModule(strings.TrimPrefix(key, envPrefix))
		if name == "" {
			unknown = append(unknown, key)
			continue
		}
		if AlwaysOn(name) {
			unknown = append(unknown, key+" (always on, not switchable)")
			continue
		}
		if !Known(name) {
			unknown = append(unknown, key)
			continue
		}
		on, err := parseSwitch(val)
		if err != nil {
			bad = append(bad, fmt.Sprintf("%s: %v", key, err))
			continue
		}
		s.enabled[name] = on
	}
	if len(unknown) == 0 && len(bad) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("invalid module config:")
	for _, name := range unknown {
		b.WriteString("\n  - unknown module ")
		b.WriteString(name)
	}
	for _, e := range bad {
		b.WriteString("\n  - ")
		b.WriteString(e)
	}
	return fmt.Errorf("%s", b.String())
}

// envNameToModule PITAYA_MODULE_SHOP → shop；PITAYA_MODULE_QUEST_LOG → quest_log。
func envNameToModule(suffix string) string {
	suffix = strings.TrimSpace(suffix)
	if suffix == "" {
		return ""
	}
	return strings.ToLower(suffix)
}

func parseSwitch(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case int:
		if x == 0 {
			return false, nil
		}
		if x == 1 {
			return true, nil
		}
		return false, fmt.Errorf("want bool, got %d", x)
	case int64:
		if x == 0 {
			return false, nil
		}
		if x == 1 {
			return true, nil
		}
		return false, fmt.Errorf("want bool, got %d", x)
	case float64:
		if x == 0 {
			return false, nil
		}
		if x == 1 {
			return true, nil
		}
		return false, fmt.Errorf("want bool, got %v", x)
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		if s == "" {
			return false, fmt.Errorf("empty value")
		}
		switch s {
		case "1", "true", "yes", "on":
			return true, nil
		case "0", "false", "no", "off":
			return false, nil
		}
		if b, err := strconv.ParseBool(s); err == nil {
			return b, nil
		}
		return false, fmt.Errorf("want bool, got %q", x)
	default:
		return false, fmt.Errorf("want bool, got %T", v)
	}
}
