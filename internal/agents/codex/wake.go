package codex

import (
	"context"
	"slices"
	"time"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

// WakeActivity walks the authorized catalog once, without building draft
// menus or re-reading each preceding native page for each phone-sized page.
func (c *client) WakeActivity(ctx context.Context) ([]session.Info, error) {
	scope, err := c.projectScope(ctx)
	if err != nil {
		return nil, err
	}
	var rows []session.Info
	err = c.walkThreads(ctx, scope, "", func(p project, t thread) bool {
		rows = append(rows, session.Info{ID: prefix + t.ID, Activity: c.activity(t, p)})
		return true
	})
	return rows, err
}

// WakeStatus is only called for a pending row. A question shares that
// activity hint. Never subscribe just because of the hint, or turn a status
// flag into a card. Only a live server request can supply an approval Ref.
func (c *client) WakeStatus(ctx context.Context, sessionID string) (string, approval.Ref, bool, error) {
	id := nativeID(sessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return "", approval.Ref{}, false, err
	}
	defer unlock()
	p, err := c.validate(ctx, id)
	if err != nil {
		return "", approval.Ref{}, false, err
	}
	if p.inferred() || p.worktreeRoot != "" || !slices.Contains(c.Capabilities(), "approval.decision") {
		return "", approval.Ref{}, false, nil
	}
	c.mu.Lock()
	s := c.states[id]
	c.mu.Unlock()
	if s == nil {
		// A desktop-originated request may arrive before any phone has
		// opened this thread. Recheck the live host immediately before
		// subscribing. Skip dormant threads and questions.
		var latest struct{ Thread thread }
		if err := c.call(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, &latest); err != nil {
			return "", approval.Ref{}, false, err
		}
		t := latest.Thread
		if t.ID != id || !p.matches(t) || ctx.Err() != nil {
			return "", approval.Ref{}, false, errUnavailable
		}
		if t.Status.Type != "active" || !slices.Contains(t.Status.ActiveFlags, "waitingOnApproval") {
			return "", approval.Ref{}, false, nil
		}
		s, err = c.subscribe(ctx, id, p)
		if err != nil {
			return "", approval.Ref{}, false, err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if ctx.Err() != nil || c.states[id] != s || !s.project.sameBinding(p) || s.replaying {
		return "", approval.Ref{}, false, errUnavailable
	}
	if s.status == "running" {
		for _, r := range s.pending {
			if r.loading == nil && !r.used && r.msg.SessionID == sessionID && r.msg.TurnID == s.turnID &&
				r.msg.Valid() && r.msg.ActiveAt(time.Now().UnixMilli()) {
				return s.turnID, r.msg.Ref, false, nil
			}
		}
	}
	return s.turnID, approval.Ref{}, false, nil
}
