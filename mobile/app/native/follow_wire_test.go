package main

import (
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"tapit/internal/security"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Use a private mTLS pipe to control the order of valid and invalid pushes.
// A write to net.Pipe blocks until read, so unexpected outbound requests
// cannot silently pass a test that expects cursor reuse.
type followPeer struct {
	t     *testing.T
	conn  *tls.Conn
	phone *link
}

func openFollowPeer(t *testing.T) *followPeer {
	t.Helper()
	host, e := security.Identity(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	device, e := security.Identity(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	a, b := net.Pipe()
	t.Cleanup(func() { a.Close(); b.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	t.Cleanup(cancel)
	if err := b.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client := tls.Client(a, &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{security.ControlALPN},
		Certificates: []tls.Certificate{device}, ServerName: "tapit.local",
		InsecureSkipVerify: true, VerifyConnection: pinnedHost(security.Pin(host.Leaf)), SessionTicketsDisabled: true,
	})
	ready := make(chan error, 1)
	go func() { ready <- client.HandshakeContext(ctx) }()
	server, e := security.AcceptControl(ctx, b, host, security.Pin(device.Leaf))
	if e != nil {
		t.Fatal(e)
	}
	if e := <-ready; e != nil {
		t.Fatal(e)
	}
	offer := protocol.HostOffer([]string{"agent.route", "session.read", "session.stream", "session.stop"})
	l := &link{conn: client, raw: a, cancel: cancel}
	l.wire.agents = map[string]protocol.Offer{"sample": offer, "other": offer}
	t.Cleanup(l.close)
	return &followPeer{t: t, conn: server, phone: l}
}

type followAnswer struct {
	frame protocol.Frame
	err   error
}

func (p *followPeer) exchange(id, agent string, body protocol.Payload, expectWrite bool) <-chan followAnswer {
	p.t.Helper()
	done := make(chan followAnswer, 1)
	go func() {
		r, e := p.phone.exchange(protocol.Frame{ID: id, Agent: agent, Body: body})
		done <- followAnswer{r, e}
	}()
	if expectWrite {
		raw, e := security.Read(p.conn)
		if e != nil {
			p.t.Fatal("missing wire request", e)
		}
		f, e := protocol.Decode(raw)
		if e != nil || f.ID != id || f.Agent != agent || f.Body.Kind() != body.Kind() {
			p.t.Fatal("wrong request on wire", e)
		}
	}
	return done
}
func (p *followPeer) write(f protocol.Frame) {
	p.t.Helper()
	data, e := f.Encode()
	if e != nil {
		p.t.Fatal(e)
	}
	if e := security.Write(p.conn, data); e != nil {
		p.t.Fatal(e)
	}
}
func (p *followPeer) result(done <-chan followAnswer, id string, want error) protocol.Payload {
	p.t.Helper()
	select {
	case a := <-done:
		if a.err != want || a.frame.ReplyTo != id {
			p.t.Fatal("unexpected reply", a.err, a.frame.ReplyTo)
		}
		return a.frame.Body
	case <-time.After(time.Second):
		p.t.Fatal("blocked while handling a follow reply")
		return nil
	}
}
func (p *followPeer) subscribe() *protocol.SessionRead {
	p.t.Helper()
	q := &protocol.SessionRead{SessionID: "s", TurnID: "t", Step: -1, Follow: true}
	first := p.exchange("parent", "sample", q, true)
	p.write(testPush("1", "a", 1, true))
	p.result(first, "parent", nil)
	q.Step, q.Offset = 3, 1
	second := p.exchange("local", "sample", q, false)
	p.write(testPush("2", "b", 2, true))
	if p.result(second, "local", nil).(*message.Delta).Text != "b" {
		p.t.Fatal("missing continued reply")
	}
	q.Offset = 2
	return q
}

func TestFollowOnlySkipsOldPacketsBeforeNewReply(t *testing.T) {
	p := openFollowPeer(t)
	q := p.subscribe()
	// Same cursor, different agent. Ignore one already-in-flight old
	// response and deliver only the new agent's same-session response.
	change := p.exchange("change", "other", q, true)
	p.write(testPush("3", "c", 3, true))
	fresh := testPush("4", "x", 3, true)
	fresh.ReplyTo = "change"
	p.write(fresh)
	if p.result(change, "change", nil).(*message.Delta).Text != "x" {
		t.Fatal("old data crossed routes")
	}
	q.Offset = 3
	read := p.exchange("next", "other", q, false)
	p.write(testPush("5", "d", 4, true))
	p.result(read, "", errFrame)
	if !p.phone.broken {
		t.Fatal("wrong association did not invalidate link")
	}
}

func TestFollowDrainsOnlyVerifiedReplies(t *testing.T) {
	for _, bad := range []string{"offset", "duplicate", "after-end", "unexpected"} {
		t.Run(bad, func(t *testing.T) {
			p := openFollowPeer(t)
			p.subscribe()
			stop := &session.Stop{Target: session.Target{SessionID: "s", TurnID: "t"}}
			wait := p.exchange("stop", "sample", stop, true)
			old := testPush("3", "c", 3, true)
			switch bad {
			case "offset":
				old.Body.(*protocol.ReadResult).Delta.Offset = 99
			case "duplicate":
				old.ID = "1"
			case "after-end":
				p.write(testPush("end", "", 2, false))
			case "unexpected":
				old.ReplyTo = "unknown"
			}
			p.write(old)
			p.result(wait, "", errFrame)
			if !p.phone.broken {
				t.Fatal("continued after invalid push")
			}
			// A queued operation cannot write to a link after a malformed
			// receipt. No automatic retry of the ambiguous stop is allowed.
			next := p.exchange("queued", "sample", stop, false)
			p.result(next, "", errLink)
		})
	}
}

func TestCloseInterruptsFollowRead(t *testing.T) {
	p := openFollowPeer(t)
	q := p.subscribe()
	blocked := p.exchange("next", "sample", q, false)
	p.phone.close()
	p.result(blocked, "", errLink)
}
