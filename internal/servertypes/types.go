package servertypes

import "strings"

// Backend 脚手架登记的独立集群 backend --type。
// NeedDB 为 true 时进程开库，且 /readyz 会 ping DB。
type Backend struct {
	Name   string
	NeedDB bool
}

// extraBackends 由 make new-service --type 追加；默认空，业务仍挂在 account。
var extraBackends = []Backend{
	// scaffold:backend-types:begin
	// scaffold:backend-types:end
}

// ExtraBackends 返回已登记的独立 backend（副本）。
func ExtraBackends() []Backend {
	out := make([]Backend, len(extraBackends))
	copy(out, extraBackends)
	return out
}

func normalize(serverType string) string {
	return strings.ToLower(strings.TrimSpace(serverType))
}

func extraByName(serverType string) (Backend, bool) {
	t := normalize(serverType)
	if t == "" {
		return Backend{}, false
	}
	for _, b := range extraBackends {
		if normalize(b.Name) == t {
			return b, true
		}
	}
	return Backend{}, false
}

// IsMonolith 单体 / standalone。
func IsMonolith(serverType string) bool {
	switch normalize(serverType) {
	case "monolith", "standalone":
		return true
	default:
		return false
	}
}

// IsCluster 非单体进程（需 etcd / NATS）。
func IsCluster(serverType string) bool {
	return !IsMonolith(serverType)
}

// IsFrontend 集群 TCP frontend。
func IsFrontend(serverType string) bool {
	return normalize(serverType) == "connector"
}

// IsBuiltinBackend 仓库自带的集群 backend。
func IsBuiltinBackend(serverType string) bool {
	switch normalize(serverType) {
	case "account", "room":
		return true
	default:
		return false
	}
}

// IsExtraBackend 脚手架登记的独立 backend。
func IsExtraBackend(serverType string) bool {
	_, ok := extraByName(serverType)
	return ok
}

// Known 进程 --type 是否可启动。未知 type 应直接失败，不要落到 bootstrap。
func Known(serverType string) bool {
	t := normalize(serverType)
	if t == "" {
		return false
	}
	if IsMonolith(t) || IsFrontend(t) || IsBuiltinBackend(t) || IsExtraBackend(t) {
		return true
	}
	return false
}

// NeedDB 该进程是否需要数据库。
// connector / room 默认不连库；monolith / standalone / account 连库；
// 独立 backend 以登记的 NeedDB 为准（new-service --type 默认需库）。
func NeedDB(serverType string) bool {
	t := normalize(serverType)
	switch t {
	case "monolith", "standalone", "account":
		return true
	case "connector", "room":
		return false
	}
	if b, ok := extraByName(t); ok {
		return b.NeedDB
	}
	return false
}

// HostsAccounts 该进程是否持有玩家账户库（monolith / standalone / account）。
// 其余集群进程（含需库的独立 backend）经 account.account.checkbind 复查账户。
func HostsAccounts(serverType string) bool {
	switch normalize(serverType) {
	case "monolith", "standalone", "account":
		return true
	default:
		return false
	}
}

// KnownHelp 启动失败时提示的 --type 列表。
func KnownHelp() string {
	parts := []string{"connector", "room", "account", "monolith"}
	for _, b := range extraBackends {
		name := normalize(b.Name)
		if name == "" {
			continue
		}
		parts = append(parts, name)
	}
	return strings.Join(parts, "|")
}
