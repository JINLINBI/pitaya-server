package sessionx

import (
	"bytes"
	"time"

	"github.com/topfreegames/pitaya/v3/pkg/acceptor"
	"github.com/topfreegames/pitaya/v3/pkg/acceptorwrapper"
	"github.com/topfreegames/pitaya/v3/pkg/conn/packet"
)

const kickWriteTimeout = time.Second

var kickPacket = []byte{byte(packet.Kick), 0, 0, 0}

// WrapAcceptor 包装 frontend acceptor，让空闲连接上的 Kick 一定能断开连接。
func WrapAcceptor(a acceptor.Acceptor) acceptor.Acceptor {
	w := acceptorwrapper.NewBaseWrapper(func(c acceptor.PlayerConn) acceptor.PlayerConn {
		return &kickConn{PlayerConn: c}
	})
	w.Acceptor = a
	return &w
}

type kickConn struct {
	acceptor.PlayerConn
}

// Write 对 Kick 包重设写超时。Pitaya 的 Kick 直接写连接，沿用上一次写入留下的超时，
// 空闲连接上会因超时已过而失败，且 session.Kick 失败后不会关闭连接。
// Kick 包写不出去时直接关闭底层连接，并让 session.Kick 继续关闭 agent。
func (c *kickConn) Write(b []byte) (int, error) {
	if !bytes.Equal(b, kickPacket) {
		return c.PlayerConn.Write(b)
	}
	_ = c.PlayerConn.SetWriteDeadline(time.Now().Add(kickWriteTimeout))
	if _, err := c.PlayerConn.Write(b); err != nil {
		_ = c.PlayerConn.Close()
	}
	return len(b), nil
}
