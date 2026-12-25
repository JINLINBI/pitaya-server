package modules

import "strings"

// Spec 可开关模块及其启动依赖。
// Requires 中的模块必须同时开启；不会在依赖关闭时自动打开依赖。
// Host 是集群里注册该模块的 --type；空则按名字推断（room→room，与独立 backend 同名→该 type，否则 account）。
type Spec struct {
	Name     string
	Requires []string
	Host     string
}

// alwaysOn 不可关闭：账户、connector 绑会话、JWT、配置热更、健康检查与管理口。
var alwaysOn = map[string]struct{}{
	"account":   {},
	"connector": {},
}

// builtins 仓库自带可开关样例。缺省全部开启。
var builtins = []Spec{
	{Name: "inventory", Host: "account"},
	{Name: "friends", Host: "account"},
	{Name: "mailbox", Host: "account"},
	{Name: "shop", Requires: []string{"inventory"}, Host: "account"},
	{Name: "room", Host: "room"},
	{Name: "roominvite", Requires: []string{"room", "friends"}, Host: "account"},
	{Name: "party", Requires: []string{"room"}, Host: "account"},
}

func normalize(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// Catalog 返回内置 + 脚手架登记的可开关模块（副本）。
func Catalog() []Spec {
	out := make([]Spec, 0, len(builtins)+len(extraModules))
	out = append(out, builtins...)
	out = append(out, extraModules...)
	return out
}

func catalogMap() map[string]Spec {
	m := make(map[string]Spec, len(builtins)+len(extraModules))
	for _, s := range Catalog() {
		name := normalize(s.Name)
		if name == "" {
			continue
		}
		s.Name = name
		m[name] = s
	}
	return m
}

// AlwaysOn 该名字是否为不可关闭的平台能力。
func AlwaysOn(name string) bool {
	_, ok := alwaysOn[normalize(name)]
	return ok
}

// Known 该名字是否为已登记的可开关模块。
func Known(name string) bool {
	_, ok := catalogMap()[normalize(name)]
	return ok
}
