package mailbox

import (
	"context"
	"testing"

	domain "github.com/JINLINBI/pitaya-server/internal/domain/mailbox"
	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/store"
)

func TestMailboxHandlerSendListRequiresBind(t *testing.T) {
	st, err := store.OpenMemory()
	if err != nil {
		t.Fatal(err)
	}
	h := New(Deps{Mailbox: domain.NewService(st.Mailbox, nil)})

	unauth, err := h.Send(handlertest.Unbound(), &SendReq{Title: "hi", Body: "there"})
	if err != nil || unauth.Code != 401 {
		t.Fatalf("unbound send: %+v err=%v", unauth, err)
	}

	ctx := handlertest.Bound("player-1")
	sent, err := h.Send(ctx, &SendReq{Title: "欢迎", Body: "你好"})
	if err != nil || sent.Code != 200 || sent.ID == 0 {
		t.Fatalf("send: %+v err=%v", sent, err)
	}

	list, err := h.List(ctx)
	if err != nil || list.Code != 200 || len(list.Messages) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	if list.Messages[0].Title != "欢迎" {
		t.Fatalf("list title: %+v", list.Messages[0])
	}

	other, err := h.List(handlertest.Bound("player-2"))
	if err != nil || other.Code != 200 || len(other.Messages) != 0 {
		t.Fatalf("other player should not see mail: %+v err=%v", other, err)
	}

	missing, err := h.List(context.Background())
	if err != nil || missing.Code != 401 {
		t.Fatalf("missing session: %+v err=%v", missing, err)
	}
}
