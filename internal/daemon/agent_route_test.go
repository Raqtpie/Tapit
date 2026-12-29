package daemon

import (
	"context"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/session"
)

func snapshot(ctx context.Context, adapters agents.Registry) device.Snapshot {
	return (&deviceRouter{adapters: adapters}).snapshot(ctx, protocol.Offer{})
}

func deviceReply(ctx context.Context, db repo.Store, link repo.Link, f hostRequest, adapters agents.Registry) protocol.Payload {
	return (&deviceRouter{adapters: adapters}).deviceReply(ctx, db, link, f)
}

func negotiatedRequest(t *testing.T, id, name string, body protocol.Payload, caps ...string) hostRequest {
	t.Helper()
	f := protocol.Frame{ID: id, Agent: name, Body: body}
	switch body.(type) {
	case protocol.SessionList, session.Start:
		f.Agent = ""
	}
	data, err := f.Encode()
	if err != nil {
		t.Fatal("bad request", id, err)
	}
	wire := controlWire{offers: map[string]protocol.Offer{name: protocol.HostOffer(append(caps, "agent.route"))}}
	request, err := wire.decode(data)
	if err != nil || request.blocked || request.Agent != name {
		t.Fatal("unexpected denial", id, err)
	}
	return request.hostRequest
}

func negotiatedReadResult(t *testing.T, q session.Read, result protocol.Payload) (protocol.Payload, []byte) {
	t.Helper()
	p, ok := protocol.HostReply(q, result, protocol.ClientOffer())
	if !ok {
		t.Fatal("invalid host reply", result)
	}
	out, err := (protocol.Frame{ID: "response", ReplyTo: "read", Body: p}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	f, err := protocol.Decode(out)
	if err != nil {
		t.Fatal(err)
	}
	view, ok := protocol.ClientReply(q, f.Body, protocol.ClientOffer())
	if !ok {
		t.Fatal("rejected read result", f.Body)
	}
	return view, out
}
