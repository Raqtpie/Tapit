package cc

import (
	"context"

	"tapit/protocol/approval"
)

// WakeStatus only samples a live engine. Unlike a phone read it never
// materializes the reply, refreshes CLI usage or opens a sleeping session.
// A desktop wait is a separate signal without an actionable reference.
func (b *bridge) WakeStatus(ctx context.Context, id string) (string, approval.Ref, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(id)
	if ctx.Err() != nil || e == nil || e.current.State != "running" {
		return "", approval.Ref{}, false, errInactive
	}
	turn := e.current.TID
	if a := e.ask; a != nil && a.open() && a.req.TurnID == turn && a.req.SessionID == id && a.req.Valid() {
		return turn, a.req.Ref, false, nil
	}
	return turn, approval.Ref{}, b.desktopWaiting(e, id), nil
}
