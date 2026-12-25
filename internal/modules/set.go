package modules

import (
	"fmt"
	"sort"
	"strings"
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

// ValidateProcess 进程角色与模块开关是否匹配。
// 集群 --type room 在 room 关闭时必须启动失败，避免进程看起来健康却没有任何房间路由。
func ValidateProcess(serverType string, s *Set) error {
	if s == nil {
		s = AllOn()
	}
	t := normalize(serverType)
	if t == "room" && !s.Enabled("room") {
		return fmt.Errorf("invalid module config:\n  - --type room requires module room to be enabled")
	}
	return nil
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
