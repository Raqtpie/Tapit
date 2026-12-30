package daemon

import (
	"context"
	"slices"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func (r *deviceRouter) deviceReply(ctx context.Context, db repo.Store, link repo.Link, f hostRequest) protocol.Payload {
	denied := session.Result{Code: "not_available"}
	if ctx.Err() != nil || f.Body == nil || !f.Body.Valid() {
		return denied
	}
	name := f.Agent
	if name == "" {
		return denied
	}
	adapter, err := r.adapters.Find(name)
	if err != nil {
		return denied
	}
	// Authentication and link revocation are checked for every frame. Transfer
	// continuations never wake a host or make a per-chunk adapter connection.
	if f.uploads != nil {
		switch v := f.Body.(type) {
		case *protocol.AttachmentChunk:
			return uploadReceipt(f.uploads.chunk(name, *v))
		case *protocol.AttachmentCancel:
			return uploadReceipt(f.uploads.cancel(name, *v))
		}
	}
	a, err := adapter.Open(ctx)
	if err != nil || a == nil {
		return denied
	}
	defer a.Close()
	if protocol.RequestsFast(f.Body) && !hasCapability(a, "model.fast") {
		return denied
	}

	call := agentCall{a, f, db, link}
	switch v := f.Body.(type) {
	case *protocol.AttachmentBegin:
		if f.uploads != nil && uploadAgent(name) && hasCapability(a, uploadCommand(v.Project)) {
			return uploadReceipt(f.uploads.begin(name, *v))
		}
	case *session.List, *session.History, *session.Start, *session.Task, *session.Manage, *session.Stop, *session.Continue:
		return call.sessionReply(ctx)
	case *session.RunCommand, *model.Set, *permission.Set, *message.Send, *message.Steer, *approval.Decision, *question.Answer:
		return call.commandReply(ctx)
	default:
		return agentView(ctx, a, f, link)
	}
	return denied
}

// One validated frame, bound to the runtime opened by deviceReply.
// Keep command claiming unavailable to pure view handlers.
type agentCall struct {
	agent agents.Runtime
	frame hostRequest
	db    repo.Store
	link  repo.Link
}

// Claim only after the final local check. An uncertain receipt stays claimed.
func (c agentCall) claim(ctx context.Context) bool {
	return c.frame.ID != "" && ctx.Err() == nil && c.db != nil && c.db.ClaimCommand(ctx, c.link, c.frame.ID) == nil
}

func (c agentCall) run(ctx context.Context, call func() error) protocol.Payload {
	if !c.claim(ctx) {
		return session.Result{Code: "duplicate_or_revoked"}
	}
	if err := call(); err != nil {
		return commandFailure(c.frame.Body, err)
	}
	return session.Result{Accepted: true, Code: "submitted"}
}

func liveCapabilities(a agents.Runtime) []string {
	if host, ok := a.(agents.CapabilityProvider); ok {
		return host.Capabilities()
	}
	return nil
}

func hasCapability(a agents.Runtime, name string) bool {
	return slices.Contains(liveCapabilities(a), name)
}

func workspaceReader(a agents.Runtime, caps []string) (agents.WorkspaceReader, bool) {
	reader, ok := a.(agents.WorkspaceReader)
	return reader, ok && slices.Contains(caps, "session.worktree") && slices.Contains(caps, "session.start")
}

// Plan exit is negotiated per call. Only the paired link can supply the
// identity used by Claude to bind a pending confirmation to one phone.
func planExitReader(a agents.Runtime, name string, link repo.Link, include bool) string {
	if !include || name != "cc" || link.DeviceID == "" {
		return ""
	}
	if !hasCapability(a, "permission.plan-exit") {
		return ""
	}
	return link.DeviceID
}

func permissionReply(res permission.Snapshot, includePlanExit bool) permission.Snapshot {
	if !includePlanExit {
		res.PlanExit = ""
	}
	return res
}
