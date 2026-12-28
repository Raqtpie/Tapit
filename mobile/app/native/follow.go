package main

import (
	"slices"
	"time"

	"tapit/internal/security"
	"tapit/protocol"
	"tapit/protocol/session"
)

// Only the exchange holding link.mu touches a window. The wire request ID
// and negotiated offer remain fixed even though each JS pull has a fresh
// local ID. Do not buffer content or advance past the JS reader.
type readWindow struct {
	id, agent string
	offer     protocol.Offer
	next      session.Read
	seen      [protocol.MaxFollowFrames]string
	count     int
}

func (w *readWindow) matches(agent string, q session.Read) bool {
	return w != nil && q.Follow && agent == w.agent && w.next == q
}

// A frame with More must be a running delta extending this exact cursor.
// A last frame can instead be a terminal delta, reset into a different
// turn, pending interaction or refusal. No successful action receipt is
// ever an answer to a session.read.
func (w *readWindow) consume(r protocol.Frame) (protocol.Frame, *readWindow, error) {
	if r.ReplyTo != w.id || r.Agent != "" || w.count >= len(w.seen) ||
		slices.Contains(w.seen[:w.count], r.ID) {
		return protocol.Frame{}, nil, errFrame
	}
	view, ok := protocol.ClientReply(&w.next, r.Body, w.offer)
	if !ok {
		return protocol.Frame{}, nil, errFrame
	}
	w.seen[w.count] = r.ID
	w.count++
	var next *readWindow
	switch v := r.Body.(type) {
	case *protocol.ReadResult:
		if v.More {
			if v.Delta == nil || w.count >= protocol.MaxFollowFrames {
				return protocol.Frame{}, nil, errFrame
			}
			cursor, ok := protocol.FollowCursor(w.next, *v.Delta)
			if !ok {
				return protocol.Frame{}, nil, errFrame
			}
			w.next, next = cursor, w
		}
	case *session.Result:
		if v.Accepted {
			return protocol.Frame{}, nil, errFrame
		}
	default:
		return protocol.Frame{}, nil, errFrame
	}
	r.Body = view
	return r, next, nil
}

func (l *link) transfer(frame protocol.Frame, data []byte, request protocol.Payload, offer protocol.Offer) (protocol.Frame, error) {
	if l.conn.SetDeadline(time.Now().Add(exchangeBudget(frame.Body))) != nil {
		return protocol.Frame{}, errLink
	}
	prior := l.follow
	l.follow = nil
	var window *readWindow
	q, read := request.(*session.Read)
	if read && prior.matches(frame.Agent, *q) {
		// Only a matching foreground cursor may consume the next push.
		window, prior = prior, nil
	} else {
		// A new request cancels the previous stream. Send it once before
		// draining old packets so controls never wait for a terminal frame.
		if prior != nil && prior.id == frame.ID {
			return protocol.Frame{}, errFrame
		}
		if err := security.Write(l.conn, data); err != nil {
			return protocol.Frame{}, errLink
		}
		if read && q.Follow {
			window = &readWindow{id: frame.ID, agent: frame.Agent, offer: offer, next: *q}
		}
	}
	for {
		raw, err := security.Read(l.conn)
		if err != nil {
			return protocol.Frame{}, errLink
		}
		r, err := protocol.Decode(raw)
		if err != nil {
			return protocol.Frame{}, errFrame
		}
		if prior != nil && r.ReplyTo == prior.id {
			// In-flight replies precede the first new reply on this ordered
			// stream. Never accept them after it or beyond the old budget.
			if _, prior, err = prior.consume(r); err != nil {
				return protocol.Frame{}, err
			}
			continue
		}
		if window == nil {
			return l.wire.reply(request, offer, frame.ID, r)
		}
		view, next, err := window.consume(r)
		if err != nil {
			return protocol.Frame{}, err
		}
		l.follow = next
		view.ReplyTo = frame.ID
		return view, nil
	}
}
