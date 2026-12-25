package accountpb

import (
	"testing"

	"github.com/golang/protobuf/proto"
)

func TestBindCheckMessagesRoundTripPitayaProto(t *testing.T) {
	req := &BindCheckReq{PlayerId: "42"}
	raw, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal req: %v", err)
	}
	gotReq := &BindCheckReq{}
	if err := proto.Unmarshal(raw, gotReq); err != nil {
		t.Fatalf("unmarshal req: %v", err)
	}
	if gotReq.GetPlayerId() != "42" {
		t.Fatalf("player_id=%q", gotReq.GetPlayerId())
	}

	resp := &BindCheckResp{Code: 403, Msg: "account disabled"}
	raw, err = proto.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal resp: %v", err)
	}
	gotResp := &BindCheckResp{}
	if err := proto.Unmarshal(raw, gotResp); err != nil {
		t.Fatalf("unmarshal resp: %v", err)
	}
	if gotResp.GetCode() != 403 || gotResp.GetMsg() != "account disabled" {
		t.Fatalf("resp=%+v", gotResp)
	}
}
