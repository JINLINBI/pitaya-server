// 由 scripts/new-service_test.sh 复制进生成的 group 服务后运行，只依赖模板的公开接口。
package xzgroup

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/config"
	"github.com/topfreegames/pitaya/v3/pkg/constants"
	"github.com/topfreegames/pitaya/v3/pkg/groups"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

type regressApp struct {
	pitaya.Pitaya
	g         *groups.MemoryGroupService
	addErr    error
	removeErr error
}

func (a *regressApp) GetServerID() string { return "xz-1" }
func (a *regressApp) GroupCreate(ctx context.Context, g string) error {
	return a.g.GroupCreate(ctx, g)
}
func (a *regressApp) GroupAddMember(ctx context.Context, g, uid string) error {
	if a.addErr != nil {
		return a.addErr
	}
	return a.g.GroupAddMember(ctx, g, uid)
}
func (a *regressApp) GroupRemoveMember(ctx context.Context, g, uid string) error {
	if a.removeErr != nil {
		return a.removeErr
	}
	return a.g.GroupRemoveMember(ctx, g, uid)
}
func (a *regressApp) in(g, uid string) bool {
	ok, _ := a.g.GroupContainsMember(context.Background(), g, uid)
	return ok
}

func regressSetup(t *testing.T) (*regressApp, *Handler) {
	t.Helper()
	a := &regressApp{g: groups.NewMemoryGroupService(config.MemoryGroupConfig{TickDuration: time.Minute})}
	h := New(Deps{App: a})
	h.Init()
	t.Cleanup(func() { _ = a.g.GroupDelete(context.Background(), GroupName) })
	return a, h
}

// regressFront 模拟 connector 上的会话数据。
type regressFront struct {
	data    map[string]interface{}
	pushErr error
	pushes  int
}

type regressBackend struct {
	session.Session
	front *regressFront
}

func (b *regressBackend) PushToFront(context.Context) error {
	b.front.pushes++
	if b.front.pushErr != nil {
		return b.front.pushErr
	}
	b.front.data = maps.Clone(b.GetData())
	return nil
}

func (f *regressFront) request(uid string) (context.Context, session.Session) {
	base := handlertest.Bound(uid).Value(constants.SessionCtxKey).(session.Session)
	_ = base.SetData(maps.Clone(f.data))
	s := &regressBackend{Session: base, front: f}
	return context.WithValue(context.Background(), constants.SessionCtxKey, session.Session(s)), s
}

func (f *regressFront) group() string {
	v, _ := f.data[SessionGroupID].(string)
	return v
}

func regressOK(t *testing.T, resp *JoinResponse, err error) {
	t.Helper()
	if err != nil || resp == nil || resp.Code != 200 {
		t.Fatalf("resp=%+v err=%v", resp, err)
	}
}

func TestRegressJoinIdempotentAndPushed(t *testing.T) {
	a, h := regressSetup(t)
	f := &regressFront{data: map[string]interface{}{}}
	ctx, _ := f.request("p1")
	resp, err := h.Join(ctx)
	regressOK(t, resp, err)
	if f.group() != GroupName {
		t.Fatalf("join should push SessionGroupID, front=%q", f.group())
	}
	ctx, _ = f.request("p1")
	resp, err = h.Join(ctx)
	regressOK(t, resp, err)
	if !a.in(GroupName, "p1") {
		t.Fatal("p1 should stay in group")
	}

	// leftover 成员重试 Join 应补上会话标记。
	if err := a.g.GroupAddMember(context.Background(), GroupName, "p2"); err != nil {
		t.Fatal(err)
	}
	f2 := &regressFront{data: map[string]interface{}{}}
	ctx, _ = f2.request("p2")
	resp, err = h.Join(ctx)
	regressOK(t, resp, err)
	if f2.group() != GroupName {
		t.Fatalf("leftover join should push SessionGroupID, front=%q", f2.group())
	}

	a.addErr = errors.New("add failed")
	ctx, _ = f.request("p3")
	if _, err := h.Join(ctx); !errors.Is(err, a.addErr) {
		t.Fatalf("add error: %v", err)
	}
}

func TestRegressJoinPushFailureRollsBack(t *testing.T) {
	a, h := regressSetup(t)
	pushErr := errors.New("push failed")
	f := &regressFront{data: map[string]interface{}{}, pushErr: pushErr}
	ctx, s := f.request("p1")
	if _, err := h.Join(ctx); !errors.Is(err, pushErr) {
		t.Fatalf("join push error: %v", err)
	}
	if a.in(GroupName, "p1") {
		t.Fatal("failed join should leave the group")
	}
	if v, _ := s.Get(SessionGroupID).(string); v != "" {
		t.Fatalf("failed join should clear SessionGroupID, got %q", v)
	}
}

func TestRegressLeave(t *testing.T) {
	a, h := regressSetup(t)
	f := &regressFront{data: map[string]interface{}{}}
	ctx, _ := f.request("p1")
	resp, err := h.Join(ctx)
	regressOK(t, resp, err)

	a.removeErr = errors.New("remove failed")
	ctx, s := f.request("p1")
	if _, err := h.Leave(ctx); !errors.Is(err, a.removeErr) {
		t.Fatalf("leave remove error: %v", err)
	}
	if v, _ := s.Get(SessionGroupID).(string); v != GroupName {
		t.Fatalf("failed leave should keep SessionGroupID, got %q", v)
	}
	a.removeErr = nil

	f.pushErr = errors.New("push failed")
	ctx, _ = f.request("p1")
	if _, err := h.Leave(ctx); !errors.Is(err, f.pushErr) {
		t.Fatalf("leave push error: %v", err)
	}
	f.pushErr = nil
	// 成员已退出，重试 Leave 完成推送。
	ctx, _ = f.request("p1")
	resp, err = h.Leave(ctx)
	regressOK(t, resp, err)
	if f.group() != "" {
		t.Fatalf("leave should clear front SessionGroupID, got %q", f.group())
	}

	if err := a.g.GroupDelete(context.Background(), GroupName); err != nil {
		t.Fatal(err)
	}
	ctx, _ = f.request("p1")
	resp, err = h.Leave(ctx)
	regressOK(t, resp, err)
}

func TestRegressFrontendSessionAndDisconnect(t *testing.T) {
	a, h := regressSetup(t)
	handlertest.Bound("gate")
	pool := session.NewSessionPool()
	var app pitaya.Pitaya = a
	AttachFrontendLeaveHook(pool, &app)

	s := pool.NewSession(nil, true, "p1")
	ctx := context.WithValue(context.Background(), constants.SessionCtxKey, s)
	resp, err := h.Join(ctx)
	regressOK(t, resp, err)
	resp, err = h.Join(ctx)
	regressOK(t, resp, err)
	if n := len(s.GetOnCloseCallbacks()); n != 1 {
		t.Fatalf("OnClose callbacks=%d, want 1", n)
	}
	s.GetOnCloseCallbacks()[0]()
	if a.in(GroupName, "p1") {
		t.Fatal("OnClose should remove member")
	}

	resp, err = h.Join(ctx)
	regressOK(t, resp, err)
	resp, err = h.Leave(ctx)
	regressOK(t, resp, err)

	// connector 断线钩子：有标记和无标记都清理默认 group。
	for _, mark := range []string{GroupName, ""} {
		if err := a.g.GroupAddMember(context.Background(), GroupName, "p2"); err != nil {
			t.Fatal(err)
		}
		s2 := pool.NewSession(nil, true, "p2")
		_ = s2.Set(SessionGroupID, mark)
		for _, fn := range pool.GetSessionCloseCallbacks() {
			fn(s2)
		}
		if a.in(GroupName, "p2") {
			t.Fatalf("disconnect hook should remove member (mark=%q)", mark)
		}
	}
}
