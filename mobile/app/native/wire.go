package main

import (
	"tapit/protocol"
	"tapit/protocol/session"
	"time"
)

// Connection-local capability intersections. Never cache across reconnects.
type controlWire struct {
	device protocol.Offer
	agents map[string]protocol.Offer
}

func exchangeBudget(body protocol.Payload) time.Duration {
	if v, ok := body.(*session.Start); ok && (v.Agent == "agy" || v.Worktree != nil) {
		return v.HostBudget() + 5*time.Second
	}
	return 35 * time.Second
}

func (w *controlWire) offer(f protocol.Frame) protocol.Offer {
	switch b := f.Body.(type) {
	case *protocol.DeviceHello:
		return b.Offer
	case *protocol.PushRegister, *protocol.PushUnregister, *protocol.PushResolve:
		return w.device
	case *session.Start:
		return w.agents[b.Agent]
	case *protocol.SessionList:
		return w.agents[b.Agent]
	default:
		if f.Agent != "" && w.agents[f.Agent].Has("controls", "agent.route") {
			return w.agents[f.Agent]
		}
	}
	return protocol.Offer{}
}

// The JS view uses a separate component for replies, questions and approvals.
// Check the negotiated envelope before exposing an event to the UI.
func (w *controlWire) reply(request protocol.Payload, offer protocol.Offer, id string, r protocol.Frame) (protocol.Frame, error) {
	if r.ReplyTo != id || r.Agent != "" {
		return protocol.Frame{}, errFrame
	}
	if body, ok := r.Body.(*protocol.ReadResult); ok && body.More {
		return protocol.Frame{}, errFrame // only readWindow can consume these
	}
	view, ok := protocol.ClientReply(request, r.Body, offer)
	if !ok {
		return protocol.Frame{}, errFrame
	}
	if snapshot, ok := r.Body.(*protocol.DeviceSnapshot); ok {
		negotiated := make(map[string]protocol.Offer, len(snapshot.Agents))
		for _, a := range snapshot.Agents {
			if a.Available {
				negotiated[a.Name] = protocol.Negotiate(offer, a.Offer).ForAgent(a.Name)
			}
		}
		w.device = protocol.Negotiate(offer, snapshot.Offer)
		w.agents = negotiated
	} else if request.Kind() == "device.hello" {
		// The daemon drops the previous offers even when refresh fails.
		// Keep queued requests local until the next successful handshake.
		*w = controlWire{}
	}
	r.Body = view
	return r, nil
}
