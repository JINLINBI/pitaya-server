package modules

import (
	"fmt"
	"sort"
	"strings"

	"github.com/JINLINBI/pitaya-server/internal/servertypes"
)

// Set 启动时解析后的模块开关。nil 视为全部开启（与缺省配置一致）。
type Set struct {
	enabled map[string]bool
}

// AllOn 返回全部已登记模块开启的集合。
func AllOn() *Set {
	s := &Set{enabled: make(map[string]bool)}
	for name := range catalogMap() {
		s.enabled[name] = true
	}
	return s
}

// Enabled 模块是否开启。平台能力（account / connector）恒为 true。
// 未出现在目录中的名字视为关闭，避免把未知模块当成已接线。
func (s *Set) Enabled(name string) bool {
	name = normalize(name)
	if name == "" {
		return false
	}
	if AlwaysOn(name) {
		return true
	}
	if s == nil || s.enabled == nil {
		return Known(name)
	}
	on, ok := s.enabled[name]
	return ok && on
}

// Validate 校验依赖：调用方开启而其依赖关闭时失败。不自动打开依赖。
func (s *Set) Validate() error {
	if s == nil {
		s = AllOn()
	}
	var errs []string
	cat := catalogMap()
	names := make([]string, 0, len(cat))
	for name := range cat {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !s.Enabled(name) {
			continue
		}
		spec := cat[name]
		for _, dep := range spec.Requires {
			dep = normalize(dep)
			if dep == "" {
				continue
			}
			if AlwaysOn(dep) {
				continue
			}
			if !Known(dep) {
				errs = append(errs, fmt.Sprintf("module %s requires unknown module %s", name, dep))
				continue
			}
			if !s.Enabled(dep) {
				errs = append(errs, fmt.Sprintf("module %s requires %s, but %s is disabled", name, dep, dep))
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("invalid module config:")
	for _, e := range errs {
		b.WriteString("\n  - ")
		b.WriteString(e)
	}
	return fmt.Errorf("%s", b.String())
}

// hostOf 该模块在集群中由哪个 --type 注册。
func hostOf(spec Spec) string {
	if h := normalize(spec.Host); h != "" {
		return h
	}
	name := normalize(spec.Name)
	if name == "room" {
		return "room"
	}
	if servertypes.IsExtraBackend(name) {
		return name
	}
	return "account"
}

// modulesServedBy 该进程角色应当注册的模块（含始终开启的平台能力）。
func modulesServedBy(serverType string) []string {
	t := normalize(serverType)
	if t == "standalone" {
		t = "monolith"
	}
	switch t {
	case "connector":
		return []string{"connector"}
	case "account":
		out := []string{"account"}
		for _, spec := range Catalog() {
			if hostOf(spec) == "account" {
				out = append(out, normalize(spec.Name))
			}
		}
		return out
	case "monolith":
		out := []string{"account", "connector"}
		for _, spec := range Catalog() {
			out = append(out, normalize(spec.Name))
		}
		return out
	case "room":
		return []string{"room"}
	default:
		var out []string
		for _, spec := range Catalog() {
			if hostOf(spec) == t {
				out = append(out, normalize(spec.Name))
			}
		}
		return out
	}
}

// ValidateProcess 进程角色与模块开关是否匹配。
// 集群 --type room 在 room 关闭时必须启动失败。
// 任一进程角色若没有任何该角色应当服务的已开启模块，也启动失败，避免空健康进程。
// 不自动打开已关闭的模块。
func ValidateProcess(serverType string, s *Set) error {
	if s == nil {
		s = AllOn()
	}
	t := normalize(serverType)
	if t == "standalone" {
		t = "monolith"
	}
	if t == "room" && !s.Enabled("room") {
		return fmt.Errorf("invalid module config:\n  - --type room requires module room to be enabled")
	}
	for _, name := range modulesServedBy(t) {
		if s.Enabled(name) {
			return nil
		}
	}
	return fmt.Errorf("invalid module config:\n  - --type %s has no enabled module to serve", t)
}

// Summary 日志用摘要：开启与关闭的模块名。
func (s *Set) Summary() string {
	if s == nil {
		s = AllOn()
	}
	var on, off []string
	for _, spec := range Catalog() {
		name := normalize(spec.Name)
		if s.Enabled(name) {
			on = append(on, name)
		} else {
			off = append(off, name)
		}
	}
	sort.Strings(on)
	sort.Strings(off)
	if len(off) == 0 {
		return "modules=all-on"
	}
	return fmt.Sprintf("modules_on=%s modules_off=%s", strings.Join(on, ","), strings.Join(off, ","))
}
