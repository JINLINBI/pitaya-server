package sessiondump

import (
	"reflect"
	"strings"
	"sync"
	"unsafe"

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

func listSessions(pool session.SessionPool) []session.Session {
	val := reflect.ValueOf(pool)
	if !val.IsValid() {
		return nil
	}
	if val.Kind() == reflect.Pointer {
		if val.IsNil() {
			return nil
		}
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct {
		return nil
	}
	field := val.FieldByName("sessionsByID")
	if !field.IsValid() || !field.CanAddr() {
		return nil
	}
	// sessionsByID 是 Pitaya 未导出的 sync.Map；不能 Call 未导出字段上的方法，改为对原地址 Range。
	m := (*sync.Map)(unsafe.Pointer(field.UnsafeAddr()))
	var out []session.Session
	m.Range(func(_, v any) bool {
		if s, ok := v.(session.Session); ok {
			out = append(out, s)
		}
		return true
	})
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
