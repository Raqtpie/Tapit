package daemon

import (
	"context"
	"encoding/json"
	"slices"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

func openFileStream(ctx context.Context, f hostRequest, adapters agents.Registry, q session.FileStream) (*fileStream, bool) {
	if ctx.Err() != nil || f.files == nil || !q.Valid() || f.Agent == "" {
		return nil, false
	}
	adapter, err := adapters.Find(f.Agent)
	if err != nil {
		return nil, false
	}
	a, err := adapter.Open(ctx)
	if err != nil || a == nil {
		return nil, false
	}
	defer a.Close()
	owner, ok := a.(agents.FileAuthority)
	if !ok || !hasCapability(a, "session.history") {
		return nil, false
	}
	return f.files.openStream(ctx, f.Agent, owner, q)
}

// A row count alone does not bound the escaped JSON. Preserve a valid
// prefix and mark partial results instead of closing the control channel.
func fitCatalog[T any](items []T, incomplete *bool) []T {
	remaining := protocol.MaxBytes - (16 << 10)
	for i := range items {
		data, err := json.Marshal(items[i])
		remaining -= len(data) + 1
		if err != nil || remaining < 0 {
			*incomplete = true
			return items[:i:i]
		}
	}
	return items
}

func agentView(ctx context.Context, a agents.Runtime, f hostRequest, link repo.Link) protocol.Payload {
	name := f.Agent
	denied := session.Result{Code: "not_available"}
	switch v := f.Body.(type) {
	case *protocol.StepsRead:
		if reader, ok := a.(agents.StepReader); ok && hasCapability(a, "session.step") {
			if res, err := reader.Steps(ctx, *v); err == nil {
				if page, ok := stepSnapshot(*v, res); ok {
					return page
				}
			}
		}
	case *protocol.ContextRead:
		if reader, ok := a.(agents.ContextReader); ok && hasCapability(a, "session.context") {
			if res, err := reader.Context(ctx, *v); err == nil && res.SessionID == v.SessionID && res.Valid() {
				return res
			}
		}
	case *protocol.ChangesRead:
		if reader, ok := a.(agents.ChangesReader); ok && hasCapability(a, "session.changes") {
			if res, err := reader.Changes(ctx, *v); err == nil && v.Matches(res) && res.Valid() {
				return res
			}
		}
	case *session.PanelRead:
		caps := liveCapabilities(a)
		if reader, ok := a.(agents.PanelReader); ok && slices.Contains(caps, "session.panel") {
			if res, err := reader.Panel(ctx, *v); err == nil && res.SessionID == v.SessionID && res.Project == v.Project && res.Valid() {
				res.Items = fitCatalog(res.Items, &res.Incomplete)
				return protocol.ProjectPanel(res, slices.Contains(caps, "session.history"), slices.Contains(caps, "message.send"))
			}
		}
	case *session.CommandsRead:
		if handler, ok := a.(agents.CommandHandler); ok && hasCapability(a, "session.commands") {
			if res, err := handler.Commands(ctx, *v); err == nil && res.SessionID == v.SessionID && res.Project == v.Project && res.Valid() {
				res.Items = fitCatalog(res.Items, &res.Incomplete)
				return res
			}
		}
	case *session.WorkspaceRead:
		if reader, ok := workspaceReader(a, liveCapabilities(a)); ok && v.Agent == name {
			if res, err := reader.Workspace(ctx, *v); err == nil && res.Agent == name && res.Project == v.Project && res.Valid() {
				return res
			}
		}
	case *model.Read:
		if reader, ok := a.(agents.ModelReader); ok {
			if res, e := reader.ModelSettings(ctx, *v); e == nil && res.SessionID == v.SessionID && res.Valid() {
				return res
			}
		}
	case *permission.Read:
		if reader, ok := a.(agents.PermissionReader); ok {
			q := *v
			q.Reader = planExitReader(a, name, link, q.IncludePlanExit)
			q.IncludePlanExit = q.Reader != ""
			if res, err := reader.Permissions(ctx, q); err == nil && res.SessionID == q.SessionID && res.Valid() {
				return permissionReply(res, q.IncludePlanExit)
			}
		}
	case *session.FileRead:
		if owner, ok := a.(agents.FileAuthority); ok {
			if out, ok := f.files.read(ctx, name, owner, *v); ok {
				return out
			}
		}
		return denied
	case *session.PreviewStop:
		return previewReply(ctx, a, v.SessionID)
	case *session.Read:
		if v.Follow && !hasCapability(a, "session.read") {
			return denied
		}
		return readReply(ctx, a, name, *v)
	}
	return denied
}
