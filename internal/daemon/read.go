package daemon

import (
	"context"

	"tapit/internal/agents"
	"tapit/internal/display"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// Only the three session.read outcomes are meaningful. Never forward an
// unrelated payload, including a valid response meant for another operation.
func readReply(ctx context.Context, a agents.Runtime, name string, v session.Read) protocol.Payload {
	denied := session.Result{Code: "not_available"}
	q := hostRead(a, name, v)
	res, err := a.Read(ctx, q)
	if err != nil {
		return denied
	}
	switch p := res.(type) {
	case *message.Delta:
		if p != nil {
			res = *p
		}
	case *approval.Request:
		if p != nil {
			res = *p
		}
	case *question.Request:
		if p != nil {
			res = *p
		}
	}
	switch p := res.(type) {
	case message.Delta:
		if p.SessionID != v.SessionID {
			return denied
		}
		if p.PromptSuggestion != "" && (!q.IncludePromptSuggestion || !p.CanSuggest() ||
			!message.ValidPromptSuggestion(p.PromptSuggestion) || !display.SafeText(p.PromptSuggestion)) {
			p.PromptSuggestion = ""
		}
		host, declares := a.(agents.CapabilityProvider)
		terminalCC := (p.ApprovalExpired || p.ContinuationBlocked) &&
			p.Final && p.TurnID != "idle" && declares && supportsCCContinuation(name, host.Capabilities())
		p.ApprovalExpired = p.ApprovalExpired && v.IncludeApprovalExpiry && terminalCC && p.State == "completed"
		p.ContinuationBlocked = p.ContinuationBlocked && v.IncludeContinuationState && terminalCC && p.State == "cancelled"
		p.DesktopApprovalPending = p.DesktopApprovalPending && q.IncludeDesktopApproval &&
			!p.Final && p.State == "running" && p.TurnID != "idle" && p.TurnID != ""
		if p.Valid() {
			return p
		}
	case approval.Request:
		if card, ok := approvalReply(name, v, q, p); ok {
			return card
		}
	case question.Request:
		if v.IncludeQuestion && p.SessionID == v.SessionID && p.Valid() {
			return p
		}
	}
	return denied
}
