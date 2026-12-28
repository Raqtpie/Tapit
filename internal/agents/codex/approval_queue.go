package codex

import (
	"encoding/json"
	"slices"

	"tapit/protocol/approval"
)

// Only an App Server request with a replyable string or integer ID may
// establish an approval. Ignore notifications and response-shaped packets
// before they can seed a turn, including while a subscription is replaying.
func approvalRPC(p packet) bool {
	if len(p.ID) == 0 || len(p.Result) != 0 || len(p.Error) != 0 {
		return false
	}
	if p.ID[0] == '"' {
		var id string
		return json.Unmarshal(p.ID, &id) == nil && id != ""
	}
	var id *int64
	return json.Unmarshal(p.ID, &id) == nil && id != nil
}

// A pending entry reserves the native request ID in notification order. Until
// it is replaced by a reviewed request it has no approval ID and cannot be
// returned to a device. Packets and decoded items are immutable after receipt.
type approvalInput struct {
	packet  packet
	event   notification
	preview item
}

func (c *client) enqueueApproval(s *state, p packet, ev notification) {
	if len(p.ID) == 0 || string(p.ID) == "null" || ev.ItemID == "" || len(s.pending) >= 12 {
		return
	}
	for _, r := range s.pending {
		if string(r.id) == string(p.ID) {
			return
		}
	}
	// Plain commands and network offers need no filesystem access.
	if p.Method == "item/commandExecution/requestApproval" && ev.AdditionalPermissions == nil {
		if r := c.approval(s.project, item{}, p, ev); r != nil {
			s.pending = append(s.pending, r)
		}
		return
	}
	in := &approvalInput{packet: p, event: ev}
	fileChange := p.Method == "item/fileChange/requestApproval"
	if fileChange {
		in.preview = s.items[ev.ItemID]
		if in.preview.ID != ev.ItemID {
			return
		}
	}
	slot := &request{
		id: p.ID, fileChange: fileChange, loading: in,
		msg: approval.Request{Ref: approval.Ref{CallID: ev.ItemID, TurnID: ev.TurnID, SessionID: prefix + ev.ThreadID}},
	}
	s.pending = append(s.pending, slot)
}

// Called under c.mu. One worker per thread drains up to the existing queue
// bound. Preview changes replace the reservation itself, coalescing repeated
// updates rather than starting a goroutine for every notification.
func (c *client) reviewWork(s *state) func() {
	if s.reviewing || s.replaying || !slices.ContainsFunc(s.pending, awaitingReview) {
		return nil
	}
	s.reviewing = true
	return func() {
		for slot := c.nextReview(s); slot != nil; slot = c.nextReview(s) {
			c.inspectReview(s, slot)
		}
	}
}

func awaitingReview(r *request) bool { return r.loading != nil }

// Relinquish the worker slot atomically with finding an empty queue. A
// concurrent enqueue either gets picked up here or starts the next worker.
func (c *client) nextReview(s *state) *request {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.IndexFunc(s.pending, awaitingReview); i >= 0 {
		slot := s.pending[i]
		select {
		case <-c.done:
		default:
			if c.states[slot.loading.event.ThreadID] == s {
				return slot
			}
		}
	}
	s.reviewing = false
	return nil
}

// A desktop decision, preview change or new turn can arrive mid-read.
// Only the exact live reservation may be published.
func (c *client) inspectReview(s *state, slot *request) {
	in := slot.loading
	r := c.approval(s.project, in.preview, in.packet, in.event)

	c.mu.Lock()
	defer c.mu.Unlock()
	select {
	case <-c.done:
		return
	default:
	}
	ev := slot.loading.event
	i := slices.Index(s.pending, slot)
	if i < 0 || c.states[ev.ThreadID] != s {
		return
	}
	if r == nil || s.turnID != ev.TurnID || s.status != "running" {
		s.pending = slices.Delete(s.pending, i, i+1)
		return
	}
	s.pending[i] = r
}
