package daemon

import (
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/session"
)

// One instance per authenticated stream. ALPN fixes the decoder for its
// entire lifetime. A hello refresh replaces every per-agent intersection.
type controlWire struct {
	files       fileTable
	uploads     uploadTable
	offers      map[string]protocol.Offer
	deviceOffer protocol.Offer
}

// hostRequest is internal dispatch data. It has no wire encoding.
type hostRequest struct {
	files   *fileTable
	uploads *uploadTable
	ID      string
	Agent   string
	Body    protocol.Payload
}

type controlRequest struct {
	hostRequest
	offer   protocol.Offer
	blocked bool // Decoded, but not negotiated. Never pass to an adapter.
}

func (w *controlWire) decode(data []byte) (controlRequest, error) {
	f, err := protocol.Decode(data)
	if err != nil || f.ReplyTo != "" {
		return controlRequest{}, protocol.ErrInvalid
	}
	q := controlRequest{hostRequest: hostRequest{ID: f.ID, Agent: f.Agent, Body: f.Body}, blocked: true}
	switch p := f.Body.(type) {
	case *protocol.DeviceHello:
		q.offer = p.Offer
	case *protocol.PushRegister, *protocol.PushUnregister, *protocol.PushResolve:
		q.offer = w.deviceOffer
	case *protocol.SessionList:
		q.Agent = p.Agent
		q.offer = w.offers[p.Agent]
	case *session.Start:
		q.Agent = p.Agent
		q.offer = w.offers[p.Agent]
	default:
		// Never guess a destination from an opaque session ID.
		q.offer = w.offers[f.Agent]
		if f.Agent == "" || !q.offer.Has("controls", "agent.route") {
			return q, nil
		}
	}
	if body, ok := protocol.HostRequest(f.Body, q.offer); ok && body != nil && body.Valid() {
		q.Body = body
		if q.offer.Has("controls", "session.file.read") {
			q.files = &w.files
		}
		if q.offer.Has("attachments", "chunks") && q.offer.Has("controls", "agent.route") {
			q.uploads = &w.uploads
		}
		q.blocked = false
	}
	return q, nil
}

// A non-nil cursor means this exact encoded frame promises another reply.
// A projection or size failure always ends the stream with a normal receipt.
func (w *controlWire) encode(id string, q controlRequest, body protocol.Payload, allowMore bool) ([]byte, *session.Read, error) {
	reply := protocol.Frame{ID: id, ReplyTo: q.ID}
	if q.blocked {
		reply.Body = session.Result{Code: "not_available"}
		out, err := reply.Encode()
		return out, nil, err
	}
	if _, hello := q.Body.(*device.Hello); hello {
		// A failed snapshot must not retain capabilities from a prior hello.
		previous := w.offers
		defer func() {
			for agent := range previous {
				if o := w.offers[agent]; !o.Has("controls", "agent.route") || !o.Has("controls", "session.file.read") || !o.Has("controls", "session.history") {
					w.files.forget(agent, "")
				}
			}
			w.uploads.reconcile(w.offers)
		}()
		w.deviceOffer = protocol.Offer{}
		w.offers = nil
	}
	if projected, ok := protocol.HostReply(q.Body, body, q.offer); ok {
		var next *session.Read
		if r, ok := projected.(*protocol.ReadResult); ok && allowMore && r.Delta != nil {
			if read, ok := q.Body.(*session.Read); ok {
				if cursor, ok := protocol.FollowCursor(*read, *r.Delta); ok {
					r.More, next = true, &cursor
				}
			}
		}
		reply.Body = projected
		if out, err := reply.Encode(); err == nil {
			if snapshot, ok := projected.(*protocol.DeviceSnapshot); ok {
				w.deviceOffer = snapshot.Offer
				w.offers = make(map[string]protocol.Offer, len(snapshot.Agents))
				for _, a := range snapshot.Agents {
					if a.Available {
						w.offers[a.Name] = a.Offer
					}
				}
			}
			return out, next, nil
		}
	}
	// Never retry the operation or switch versions on an invalid receipt.
	reply.Body = failedReceipt(q.Body)
	out, err := reply.Encode()
	return out, nil, err
}
