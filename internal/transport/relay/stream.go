package relay

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/coder/websocket"
)

// Stream wraps binary WebSocket frames as a byte stream. The inner TLS stream is
// independent of WSS and terminates only at the paired endpoints. The relay's text ready signal carries no application data.
func Stream(ctx context.Context, addr, channel, role string) (net.Conn, error) {
	return Client{}.Stream(ctx, addr, channel, role, nil)
}

// waiting runs once the daemon has been admitted and before waiting for a
// mobile peer. This prevents displaying an unusable invite during admission.
func (rc Client) Stream(ctx context.Context, addr, channel, role string, waiting func() error) (net.Conn, error) {
	timeout, cancel := context.WithTimeout(ctx, 8*time.Second)
	c, err := rc.Dial(timeout, addr, channel, role)
	cancel()
	if err != nil {
		return nil, err
	}
	if waiting != nil {
		if err = waiting(); err != nil {
			closeSocket(c)
			return nil, err
		}
	}
	wait, cancelWait := context.WithTimeout(ctx, 40*time.Second)
	typ, body, err := c.Read(wait)
	cancelWait()
	if err != nil || typ != websocket.MessageText || string(body) != Ready {
		closeSocket(c)
		return nil, errors.New("relay peer not ready")
	}
	conn := websocket.NetConn(ctx, c, websocket.MessageBinary)
	c.SetReadLimit(MaxFrame)
	return &stream{conn, c}, nil
}

type stream struct {
	net.Conn
	ws *websocket.Conn
}

func (s *stream) Close() error {
	// Tear down promptly on revocation, then release NetConn deadlines and contexts.
	err := closeSocket(s.ws)
	_ = s.Conn.Close()
	return err
}
