package obs

import (
	"context"
	"errors"

	pitaya "github.com/topfreegames/pitaya/v3/pkg"
	"github.com/topfreegames/pitaya/v3/pkg/cluster"
	"github.com/topfreegames/pitaya/v3/pkg/conn/message"
	piterr "github.com/topfreegames/pitaya/v3/pkg/errors"
	"github.com/topfreegames/pitaya/v3/pkg/protos"
	"github.com/topfreegames/pitaya/v3/pkg/route"
	"github.com/topfreegames/pitaya/v3/pkg/session"
)

const rpcTimeoutCode = "PIT-408"

// WrapRPCClient 在集群 frontend 转发失败时计入 pitaya_rpc_errors_total。
// 本机 handler 错误仍由 AfterHandler 计数；backend 已返回的业务错误不在此重复加。
func WrapRPCClient(inner cluster.RPCClient) cluster.RPCClient {
	if inner == nil {
		return nil
	}
	if _, ok := inner.(*countingRPCClient); ok {
		return inner
	}
	return &countingRPCClient{RPCClient: inner}
}

// AttachRPC 在 Build 前包装集群 RPCClient（单体无 RPC，直接跳过）。
func AttachRPC(builder *pitaya.Builder) {
	if builder == nil || builder.RPCClient == nil {
		return
	}
	builder.RPCClient = WrapRPCClient(builder.RPCClient)
}

type countingRPCClient struct {
	cluster.RPCClient
}

func (c *countingRPCClient) Call(
	ctx context.Context,
	rpcType protos.RPCType,
	rt *route.Route,
	sess session.Session,
	msg *message.Message,
	server *cluster.Server,
) (*protos.Response, error) {
	res, err := c.RPCClient.Call(ctx, rpcType, rt, sess, msg, server)
	if err != nil && isRPCTransportError(err) {
		rpcErrors.Inc()
		if rt != nil {
			noteInternalRPC(rt.String())
		}
	}
	return res, err
}

func isRPCTransportError(err error) bool {
	if err == nil {
		return false
	}
	var pe *piterr.Error
	if errors.As(err, &pe) {
		// NATS 把 backend 业务错误也收成 pitaya Error；只有超时算传输失败。
		return pe.Code == rpcTimeoutCode
	}
	return true
}
