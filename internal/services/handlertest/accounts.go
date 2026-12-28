package handlertest

import (
	"context"
	"reflect"
	"strconv"
	"testing"

	gencfg "github.com/JINLINBI/pitaya-server/gen/cfg"
	domain "github.com/JINLINBI/pitaya-server/internal/domain/account"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

// UseAccounts 写入给定的十进制 player_id，并把进程级账户门换成查该库的 LocalAccounts。
// 之后用这些 UID 构造的 Bound 会话会经过真实账户复查。测试结束时清掉账户门。
func UseAccounts(t testing.TB, repo *domain.Repository, uids ...string) {
	t.Helper()
	ctx := context.Background()
	for _, uid := range uids {
		id, err := strconv.ParseUint(uid, 10, 64)
		if err != nil || id == 0 || strconv.FormatUint(id, 10) != uid {
			t.Fatalf("player uid %q must be a positive decimal id", uid)
		}
		ent := &domain.Entity{ID: id, Username: "player" + uid, PasswordHash: "unused", Status: 1}
		if err := repo.Create(ctx, ent); err != nil {
			t.Fatalf("seed account %s: %v", uid, err)
		}
	}
	svc := domain.NewService(repo, nil, func() *gencfg.Tables { return nil })
	sessionx.SetAccountGate(sessionx.LocalAccounts{Accounts: svc})
	t.Cleanup(func() { sessionx.SetAccountGate(nil) })
}

// UseMemoryAccounts 与 UseAccounts 相同，但自带一个内存账户库，供不连库的 handler 测试使用。
func UseMemoryAccounts(t testing.TB, uids ...string) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	UseAccounts(t, st.Accounts, uids...)
}

// UseDisabledAccounts 写入给定 player_id 后把它们全部禁用，并安装真实账户门。
func UseDisabledAccounts(t testing.TB, uids ...string) {
	t.Helper()
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	UseAccounts(t, st.Accounts, uids...)
	if err := st.DB.Model(&domain.Entity{}).Where("id IN ?", uids).Update("status", 0).Error; err != nil {
		t.Fatal(err)
	}
}

// DisabledCheck 返回一个检查函数，断言 handler 响应以 403 account disabled 拒绝。
// 用法：handlertest.DisabledCheck(t, "list")(h.List(ctx))
func DisabledCheck(t testing.TB, route string) func(resp any, err error) {
	return func(resp any, err error) {
		t.Helper()
		v := reflect.ValueOf(resp)
		if err != nil || v.Kind() != reflect.Pointer || v.IsNil() {
			t.Fatalf("%s: resp=%v err=%v", route, resp, err)
		}
		code, msg := v.Elem().FieldByName("Code").Int(), v.Elem().FieldByName("Msg").String()
		if code != 403 || msg != "account disabled" {
			t.Fatalf("%s: got %d %q, want 403 account disabled", route, code, msg)
		}
	}
}
