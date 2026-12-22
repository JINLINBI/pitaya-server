package sessiondump

import (
	"strings"

	"github.com/topfreegames/pitaya/v3/pkg/session"
)

// SessionView 对外 dump 的会话摘要（已脱敏）。
type SessionView struct {
	ID         int64          `json:"id"`
	UID        string         `json:"uid,omitempty"`
	Frontend   bool           `json:"frontend"`
	RemoteAddr string         `json:"remote_addr,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
}

// Dump 本进程会话列表。
type Dump struct {
	Count    int64         `json:"count"`
	Sessions []SessionView `json:"sessions"`
}

// FromPool 导出当前 frontend 会话。不包含密钥类字段。
func FromPool(pool session.SessionPool) Dump {
	out := Dump{Sessions: []SessionView{}}
	if pool == nil {
		return out
	}
	out.Count = pool.GetSessionCount()
	for _, s := range listSessions(pool) {
		if s == nil {
			continue
		}
		out.Sessions = append(out.Sessions, viewOf(s))
	}
	return out
}

func viewOf(s session.Session) SessionView {
	v := SessionView{
		ID:       s.ID(),
		UID:      strings.TrimSpace(s.UID()),
		Frontend: s.GetIsFrontend(),
		Data:     redactMap(copySessionData(s.GetData())),
	}
	if addr := s.RemoteAddr(); addr != nil {
		v.RemoteAddr = addr.String()
	}
	return v
}

// listSessions 用 Pitaya 公开 API 枚举 frontend 会话。
// SessionPool 没有 List/Range；会话 ID 从 1 递增，按 GetSessionByID 扫描直到凑齐 GetSessionCount。
func listSessions(pool session.SessionPool) []session.Session {
	if pool == nil {
		return nil
	}
	want := pool.GetSessionCount()
	if want <= 0 {
		return nil
	}
	out := make([]session.Session, 0, want)
	// 关闭的 ID 会留下空洞；上限防止异常计数导致无限扫描。
	const maxScan int64 = 10_000_000
	for id := int64(1); int64(len(out)) < want && id <= maxScan; id++ {
		if s := pool.GetSessionByID(id); s != nil {
			out = append(out, s)
		}
	}
	return out
}

func copySessionData(in map[string]interface{}) map[string]interface{} {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func redactMap(in map[string]interface{}) map[string]any {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if secretKey(k) {
			out[k] = "[redacted]"
			continue
		}
		out[k] = redactValue(v)
	}
	return out
}

func redactValue(v any) any {
	switch t := v.(type) {
	case map[string]interface{}:
		return redactMap(t)
	case map[string]string:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if secretKey(k) {
				out[k] = "[redacted]"
				continue
			}
			out[k] = val
		}
		return out
	case []interface{}:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactValue(item)
		}
		return out
	default:
		return v
	}
}

func secretKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	for _, needle := range []string{"token", "password", "secret", "jwt", "authorization", "cookie"} {
		if strings.Contains(lk, needle) {
			return true
		}
	}
	return false
}
