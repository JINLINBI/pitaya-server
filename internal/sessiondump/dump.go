package sessiondump

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/topfreegames/pitaya/v3/pkg/session"
)

const redacted = "[redacted]"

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

// FromPool 导出当前 frontend 会话。密钥字段与形如 JWT / Bearer 的值都会脱敏。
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
		out[k] = redactField(k, v)
	}
	return out
}

func redactField(key string, v any) any {
	if secretKey(key) {
		return redacted
	}
	return redactValue(v)
}

func redactValue(v any) any {
	if v == nil {
		return nil
	}
	switch t := v.(type) {
	case string:
		return redactString(t)
	case []byte:
		return redactString(string(t))
	case json.RawMessage:
		return redactString(string(t))
	case map[string]interface{}:
		return redactMap(t)
	case map[string]string:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if secretKey(k) {
				out[k] = redacted
				continue
			}
			out[k] = redactString(val)
		}
		return out
	case []interface{}:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactValue(item)
		}
		return out
	case []string:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = redactString(item)
		}
		return out
	default:
		return redactReflect(v)
	}
}

func redactString(s string) any {
	if secretValue(s) {
		return redacted
	}
	trim := strings.TrimSpace(s)
	if len(trim) >= 2 && ((trim[0] == '{' && trim[len(trim)-1] == '}') || (trim[0] == '[' && trim[len(trim)-1] == ']')) {
		var parsed any
		if err := json.Unmarshal([]byte(trim), &parsed); err == nil {
			return redactValue(parsed)
		}
	}
	return s
}

func redactReflect(v any) any {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil
		}
		rv = rv.Elem()
	}
	switch rv.Kind() {
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return v
		}
		out := make(map[string]any, rv.Len())
		for _, key := range rv.MapKeys() {
			k := key.String()
			out[k] = redactField(k, rv.MapIndex(key).Interface())
		}
		return out
	case reflect.Slice, reflect.Array:
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil
		}
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			if rv.Kind() == reflect.Slice {
				return redactString(string(rv.Bytes()))
			}
			b := make([]byte, rv.Len())
			reflect.Copy(reflect.ValueOf(b), rv)
			return redactString(string(b))
		}
		out := make([]any, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			out[i] = redactValue(rv.Index(i).Interface())
		}
		return out
	case reflect.Struct:
		raw, err := json.Marshal(rv.Interface())
		if err != nil {
			return v
		}
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return v
		}
		return redactValue(parsed)
	default:
		if rv.Kind() == reflect.String {
			return redactString(rv.String())
		}
		return v
	}
}

func secretKey(k string) bool {
	lk := strings.ToLower(strings.TrimSpace(k))
	lk = strings.ReplaceAll(lk, "-", "_")
	for _, needle := range []string{
		"token", "password", "passwd", "secret", "jwt",
		"authorization", "cookie", "credential", "apikey", "api_key",
		"private_key", "bearer",
	} {
		if strings.Contains(lk, needle) {
			return true
		}
	}
	return false
}

func secretValue(s string) bool {
	trim := strings.TrimSpace(s)
	if trim == "" {
		return false
	}
	if looksLikeJWT(trim) || looksLikeBearer(trim) || looksLikeBcrypt(trim) || looksLikePEMPrivateKey(trim) {
		return true
	}
	return false
}

func looksLikeBearer(s string) bool {
	if len(s) < 8 {
		return false
	}
	return strings.EqualFold(s[:7], "bearer ")
}

func looksLikeBcrypt(s string) bool {
	return strings.HasPrefix(s, "$2a$") || strings.HasPrefix(s, "$2b$") || strings.HasPrefix(s, "$2y$")
}

func looksLikePEMPrivateKey(s string) bool {
	up := strings.ToUpper(s)
	return strings.Contains(up, "-----BEGIN ") && strings.Contains(up, "PRIVATE KEY")
}

func looksLikeJWT(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return false
	}
	hdr, err := decodeJWTSegment(parts[0])
	if err != nil {
		return false
	}
	var meta map[string]any
	if err := json.Unmarshal(hdr, &meta); err != nil {
		return false
	}
	_, ok := meta["alg"]
	return ok
}

func decodeJWTSegment(seg string) ([]byte, error) {
	if b, err := base64.RawURLEncoding.DecodeString(seg); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(seg)
}
