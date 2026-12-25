package sessionpb

import (
	"testing"

	"github.com/golang/protobuf/proto"
)

func TestClearInstBindMessagesRoundTripPitayaProto(t *testing.T) {
	req := &ClearInstBindReq{Uid: "bob", RoomId: "room-1"}
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal req: %v", err)
	}
	gotReq := &ClearInstBindReq{}
	if err := proto.Unmarshal(raw, gotReq); err != nil {
		t.Fatalf("unmarshal req: %v", err)
	}
	if gotReq.GetUid() != "bob" || gotReq.GetRoomId() != "room-1" {
		t.Fatalf("req=%+v", gotReq)
	}

	resp := &ClearInstBindResp{Code: 200, Msg: "ok"}
	raw, err = proto.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal resp: %v", err)
	}
	gotResp := &ClearInstBindResp{}
	if err := proto.Unmarshal(raw, gotResp); err != nil {
		t.Fatalf("unmarshal resp: %v", err)
	}
	if gotResp.GetCode() != 200 || gotResp.GetMsg() != "ok" {
		t.Fatalf("resp=%+v", gotResp)
	}
}
