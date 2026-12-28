package cc

import (
	"context"
	"fmt"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
)

// Retire a marker inside the same state transition that closes its card.
// The cross-process directory lock and unlink happen after that transition.
// Until the unlink finishes another callback cannot reuse the token.
func (b *bridge) retireGuard(g *reviewGuard) {
	if b.retiring == nil {
		b.retiring = make(map[string]*reviewGuard)
	}
	if b.retiring[g.token] == nil {
		b.retiring[g.token] = g
		b.retired = append(b.retired, g)
	}
}

func (b *bridge) unlockReviews() {
	cleanup := b.retired
	b.retired = nil
	b.mu.Unlock()
	if len(cleanup) == 0 {
		return
	}
	for _, g := range cleanup {
		_ = b.discardGuard(g.token, g.marker)
	}
	b.mu.Lock()
	for _, g := range cleanup {
		delete(b.retiring, g.token)
	}
	b.mu.Unlock()
}

func (b *bridge) reviewCurrent(e *engine, a *challenge, ref approval.Ref) bool {
	return b.live(ref.SessionID) == e && e.ask == a && a.req.Ref == ref &&
		e.current.TID == ref.TurnID && e.current.State == "running" &&
		(a.nativeBinding == "" || e.matchesNativeReview(a) && b.planEngine(e.sid) == e)
}

// Called with b.mu held. Only the immutable target, request body and
// scope participate in the unlocked check. Revalidate the complete card
// before callers examine choice, delivery or lease state.
func (b *bridge) recheckReview(e *engine, a *challenge) bool {
	ref, project := a.req.Ref, e.project
	b.mu.Unlock()
	valid := b.unchanged(a, project)
	b.mu.Lock()
	return valid && b.reviewCurrent(e, a, ref) && !a.suspended
}

func (b *bridge) request(ctx context.Context, v event) any {
	if !v.HostManaged || v.Review == nil {
		return nil
	}
	if v.Review.Received != "" {
		return b.confirmReview(v)
	}
	a := b.challenge(v)
	if a == nil || a.recovery == nil {
		return nil
	}
	response := map[string]string{"call": v.Call, "tid": v.TID, "sid": v.SID, "choice": "deny"}
	response["token"] = a.recovery.token
	if v.Review.Token == "" {
		// Do not expose a card until the live callback echoed its token.
		response["choice"] = "wait"
		return response
	}
	select {
	case <-ctx.Done():
		b.mu.Lock()
		if a.choice == "retry" || a.open() {
			response["choice"] = "retry"
		}
		b.mu.Unlock()
	case <-time.After(4 * time.Second):
		response["choice"] = "wait"
	case <-a.done:
		b.mu.Lock()
		if a.choice == "retry" {
			response["choice"] = "retry"
		} else if e := b.live(v.ID); e != nil && e.ask == a && e.sid == v.SID &&
			(a.choice != "once" || b.recheckReview(e, a)) && a.live() && !a.delivered {
			response["choice"] = a.choice
		}
		a.delivered = true
		b.mu.Unlock()
	}
	return response
}
func (b *bridge) confirmReview(v event) any {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(v.ID)
	if e == nil || e.sid != v.SID || e.project != v.Project || e.current.State != "running" || e.current.TID != v.TID {
		return nil
	}
	a := e.ask
	if a == nil || !a.matches(v) || a.recovery == nil || !a.delivered || !a.recovery.consumed ||
		a.choice != v.Review.Received || (a.choice != "once" && a.choice != "deny") ||
		a.choice == "once" && !b.recheckReview(e, a) ||
		!a.live() || a.recovery.abandoned || a.recovery.confirmed {
		return nil
	}
	a.recovery.confirmed = true
	close(a.recovery.receipt)
	return map[string]string{"call": v.Call, "tid": v.TID, "sid": v.SID, "choice": "received", "token": a.recovery.token}
}
func (b *bridge) Decide(ctx context.Context, v approval.Decision) error {
	b.mu.Lock()
	a, err := b.decide(ctx, v)
	b.unlockReviews()
	if err == nil && a.control != nil {
		select {
		case ok := <-a.control.written:
			if ok {
				return nil
			}
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
		return errInactive
	}
	if err != nil || a.recovery == nil {
		return err
	}
	// This acknowledges receipt by the original hook, not success of the
	// underlying operation. In particular a native shell prompt may remain.
	select {
	case <-a.recovery.receipt:
		return nil
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if a.recovery.confirmed {
		return nil
	}
	a.recovery.abandoned = true
	a.delivered = true
	return errInactive
}

// Called under b.mu. Consume the pending marker before signaling the hook.
// A subsequent crash may lose a reply; it can never re-arm the decision.
func (b *bridge) decide(ctx context.Context, v approval.Decision) (*challenge, error) {
	e := b.live(v.SessionID)
	if !v.Valid() || e == nil || ctx.Err() != nil {
		return nil, errInactive
	}
	if e.ask == nil || !e.ask.open() || e.ask.req.Ref != v.Ref {
		return nil, agents.ErrApprovalUnavailable
	}
	choice := v.Choice
	if v.DirectoryLevels > 0 {
		choice = fmt.Sprintf("directory_session:%d", v.DirectoryLevels)
	}
	a := e.ask
	if a.deciding {
		return nil, agents.ErrApprovalUnavailable
	}
	if !a.offers(choice) {
		return nil, errInactive
	}
	// The callback may end or a new turn may replace this card during
	// target verification or marker consumption. Never decide a successor.
	a.deciding = true
	defer func() { a.deciding = false }()
	project, g := e.project, a.recovery
	b.mu.Unlock()
	valid := v.Choice == "deny" || b.unchanged(a, project) && (a.nativeScope == (nativeProposal{}) || b.planEnabled())
	if valid && g != nil {
		valid = b.discardGuard(g.token, g.marker) == nil
	}
	b.mu.Lock()
	if valid && g != nil {
		g.consumed = true
	}
	if !valid || ctx.Err() != nil || !b.reviewCurrent(e, a, v.Ref) || !a.open() {
		a.finish("deny")
		return nil, errInactive
	}
	if v.Choice == "deny" && localID.MatchString(v.SessionID) && v.TurnID == e.current.TID {
		// A failed persistence operation must never prevent a user's refusal.
		b.blockContinuation(v.SessionID, e)
		if !b.reviewCurrent(e, a, v.Ref) || !a.open() {
			a.finish("deny")
			return nil, errInactive
		}
	}
	a.finish(choice)
	return a, nil
}
