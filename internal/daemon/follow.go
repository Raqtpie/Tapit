package daemon

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"tapit/internal/security"
	repo "tapit/internal/storage/repository"
	"tapit/internal/transport/lan"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

const (
	followSample    = 35 * time.Millisecond
	followHeartbeat = 170 * time.Millisecond
)

type controlPeer struct {
	*deviceRouter
	conn      *tls.Conn
	db        repo.Store
	link      repo.Link
	wire      controlWire
	keepalive atomic.Bool
	lan       *lan.Access
}

type peerInput struct {
	data      []byte
	untilNext context.Context
}

// Only the reader touches incoming bytes. A complete new packet cancels the
// last follow (including a pending host read) before waiting for the writer.
// Decoding, negotiation, execution and all writes stay on the serving goroutine.
func (p *controlPeer) receive(ctx context.Context, authenticated *atomic.Bool, in chan<- peerInput, stop context.CancelCauseFunc) {
	var interrupt context.CancelFunc
	for {
		data, err := security.Read(p.conn)
		if err == nil && len(data) == 1 && data[0] == protocol.BinaryKeepaliveTag && authenticated.Load() && p.keepalive.Load() {
			_ = p.conn.SetReadDeadline(time.Now().Add(10 * time.Minute))
			continue
		}
		if interrupt != nil {
			interrupt()
		}
		if err != nil {
			stop(err)
			return
		}
		q := peerInput{data: data}
		q.untilNext, interrupt = context.WithCancel(ctx)
		select {
		case <-ctx.Done():
			interrupt()
			return
		case in <- q:
		}
	}
}

func (p *controlPeer) serve(parent context.Context) error {
	defer p.wire.uploads.close()
	ctx, stop := context.WithCancelCause(parent)
	// Closing the transport interrupts a blocked TLS read or write even on
	// revocation. Join the reader before this connection's state goes away.
	closeConn := sync.OnceFunc(func() { _ = p.conn.NetConn().Close() })
	after := context.AfterFunc(ctx, closeConn)
	var authenticated atomic.Bool
	in := make(chan peerInput)
	done := make(chan struct{})
	go func() { defer close(done); p.receive(ctx, &authenticated, in, stop) }()
	defer func() { after(); stop(nil); closeConn(); <-done }()
	for {
		// A phone can be in a system picker or suspended with no polling.
		// Only an authenticated device may retain an idle conversation.
		idle := 35 * time.Second
		if authenticated.Load() {
			idle = 10 * time.Minute
		}
		if err := p.conn.SetReadDeadline(time.Now().Add(idle)); err != nil {
			return err
		}
		var packet peerInput
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case packet = <-in:
		}
		p.wire.uploads.expire(time.Now())
		// A long ordinary operation (including a 55s start) has its own
		// timeout. The idle read deadline must not cut that operation short.
		if err := p.conn.SetReadDeadline(time.Time{}); err != nil {
			return err
		}
		frame, err := p.wire.decode(packet.data)
		if err != nil {
			return err
		}
		hello, ok := frame.Body.(*device.Hello)
		if !authenticated.Load() && !ok || ok && hello.DeviceID != p.link.DeviceID {
			return errors.New("unsupported message or wrong device")
		}
		if ok {
			p.keepalive.Store(frame.offer.Has("controls", "device.keepalive"))
		}
		authenticated.Store(true)
		if q, ok := frame.Body.(*session.FileStream); ok && !frame.blocked {
			if err := p.streamFile(packet.untilNext, frame, *q); err != nil {
				return err
			}
			continue
		}
		scope := ctx
		if read, ok := frame.Body.(*session.Read); ok && read.Follow && !frame.blocked {
			scope = packet.untilNext
		}
		if err := p.answer(scope, frame); err != nil {
			return err
		}
	}
}

func (p *controlPeer) answer(ctx context.Context, frame controlRequest) error {
	var sent int
	var last time.Time
	interval := followSample
	for ctx.Err() == nil {
		if sent > 0 {
			// Only a validated follow cursor can reach this point. Keep the
			// last reported position until a real sample is sent to the peer.
			delay := min(interval, time.Until(last.Add(followHeartbeat)))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(delay):
			}
		}
		if err := p.db.CheckLink(ctx, p.link); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		started := time.Now()
		var body protocol.Payload
		if _, hello := frame.Body.(*device.Hello); hello {
			state := p.snapshot(ctx, frame.offer)
			if p.lan != nil {
				state.LAN = p.lan.Offer(frame.offer.Has("controls", "device.lan"))
			}
			if p.pushEnabled {
				state.Push = []string{"fcm", "apns"}
			}
			body = state
		} else if !frame.blocked {
			timeout := requestTimeout(frame.Body)
			if sent > 0 {
				// A slow speculative read must not monopolize the phone link.
				timeout = followHeartbeat
			}
			request, cancel := context.WithTimeout(ctx, timeout)
			switch frame.Body.(type) {
			case *protocol.PushRegister, *protocol.PushUnregister, *protocol.PushResolve:
				body = p.pushReply(request, frame.Body)
			default:
				body = p.deviceReply(request, p.db, p.link, frame.hostRequest)
			}
			cancel()
		}
		if elapsed := time.Since(started); elapsed > 2*time.Second {
			slog.Warn("Agent request was slow", "operation", frame.Body.Kind(), "duration_ms", elapsed.Milliseconds())
		}
		if ctx.Err() != nil {
			return nil
		}
		if sent > 0 {
			q := frame.Body.(*session.Read)
			if delta, ok := body.(message.Delta); ok && !delta.Reset && delta.Text == "" && q.Step == delta.Step {
				if _, ok := protocol.FollowCursor(*q, delta); ok {
					interval = min(interval+15*time.Millisecond, 80*time.Millisecond)
					if time.Since(last) < followHeartbeat {
						continue
					}
				}
			} else {
				interval = followSample
			}
		}
		id, err := repo.NewID()
		if err != nil {
			return err
		}
		out, next, err := p.wire.encode(id, frame, body, sent+1 < protocol.MaxFollowFrames)
		if err != nil {
			return err
		}
		if err = p.db.CheckLink(ctx, p.link); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		if err = p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		if err = security.Write(p.conn, out); err != nil {
			return err
		}
		if next == nil {
			return nil
		}
		sent++
		last = time.Now()
		frame.Body = next
	}
	return nil
}

func (p *controlPeer) streamFile(ctx context.Context, frame controlRequest, q session.FileStream) error {
	if err := p.db.CheckLink(ctx, p.link); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	sendResult := func(body protocol.Payload) error {
		id, err := repo.NewID()
		if err != nil {
			return err
		}
		out, _, err := p.wire.encode(id, frame, body, false)
		if err != nil {
			return err
		}
		if err = p.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
		return security.Write(p.conn, out)
	}
	reqCtx, cancel := context.WithTimeout(ctx, requestTimeout(&q))
	stream, ok := openFileStream(reqCtx, frame.hostRequest, p.adapters, q)
	cancel()
	if ctx.Err() != nil {
		if ok {
			stream.close()
		}
		return nil
	}
	if !ok {
		return sendResult(session.Result{Code: "not_available"})
	}
	defer stream.close()
	if err := p.db.CheckLink(ctx, p.link); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if err := sendResult(stream.head); err != nil {
		return err
	}
	if stream.head.Length == 0 {
		stream.commit()
		return nil
	}
	abort := func(off int64) error {
		stream.abort()
		pkt, err := protocol.EncodeBinaryFileChunk(protocol.BinaryFileChunk{
			ReplyTo: frame.ID, Offset: off, Flags: protocol.BinaryFlagAbort,
		})
		if err != nil {
			return err
		}
		if err = p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		return security.Write(p.conn, pkt)
	}
	buf := make([]byte, min(int64(session.StreamChunkSize), stream.head.Length))
	end := stream.head.Offset + stream.head.Length
	checkAt := time.Now().Add(time.Second)
	for off := stream.head.Offset; off < end; {
		if ctx.Err() != nil {
			return abort(off)
		}
		n := int(min(int64(session.StreamChunkSize), end-off))
		// Recheck at the batch boundary, and once per second on slow links.
		if off+int64(n) == end || !time.Now().Before(checkAt) {
			if err := p.db.CheckLink(ctx, p.link); err != nil {
				if ctx.Err() != nil {
					return abort(off)
				}
				return err
			}
			checkAt = time.Now().Add(time.Second)
		}
		chunk, readOK := stream.readChunk(buf, off, n)
		if !readOK {
			return abort(off)
		}
		last := off+int64(n) == end
		if last && !stream.verifyFinal() {
			return abort(off)
		}
		flags := protocol.BinaryFlagMore
		if last {
			flags = protocol.BinaryFlagFinal
		}
		pkt, err := protocol.EncodeBinaryFileChunk(protocol.BinaryFileChunk{
			ReplyTo: frame.ID, Offset: off, Flags: flags, Data: chunk,
		})
		if err != nil {
			return abort(off)
		}
		if err = p.conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return err
		}
		if err = security.Write(p.conn, pkt); err != nil {
			return err
		}
		off += int64(n)
	}
	stream.commit()
	return nil
}
