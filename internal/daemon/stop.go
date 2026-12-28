package daemon

import (
	"context"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// The list has no trustworthy turn ID. A pending approval, question, inactive
// session or indeterminate state is never eligible for a batch stop.
func stopTarget(ctx context.Context, a agents.Runtime, id string) (session.StopTarget, bool) {
	// Unlike a phone read this probe must notice every kind of pending
	// prompt, even when the phone could not render it. No card is returned.
	raw, err := a.Read(ctx, session.Read{
		SessionID: id, Step: -1, IncludeQuestion: true, IncludeDesktopApproval: true,
		IncludeHostLifetime: true, IncludeApprovalDetails: true, IncludeChanges: true,
		IncludeNetwork: true, IncludeCommandFile: true, IncludeSessionChoice: true,
		IncludeApprovalScopes: hasApprovalScopes(a),
		IncludeApprovalExpiry: true, IncludeContinuationState: true,
	})
	if err != nil {
		return session.StopTarget{}, false
	}
	var d message.Delta
	switch v := raw.(type) {
	case message.Delta:
		d = v
	case *message.Delta:
		if v == nil {
			return session.StopTarget{}, false
		}
		d = *v
	default:
		return session.StopTarget{}, false
	}
	target := session.StopTarget{Target: session.Target{SessionID: d.SessionID, TurnID: d.TurnID}}
	return target, d.SessionID == id && d.Valid() && d.State == "running" && !d.Final && !d.DesktopApprovalPending && target.Valid()
}

func previewReply(ctx context.Context, a agents.Runtime, id string) protocol.Payload {
	if target, ok := stopTarget(ctx, a, id); ok {
		return target
	}
	return session.Result{Code: "stop_unavailable"}
}
