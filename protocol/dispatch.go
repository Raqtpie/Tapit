package protocol

import (
	"reflect"
	"slices"
	"time"

	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// Return pointers to match the decoder and the existing daemon dispatch.
func pointer(p Payload) Payload {
	if !present(p) || !p.Valid() {
		return nil
	}
	v := reflect.ValueOf(p)
	if v.Kind() == reflect.Pointer {
		return p
	}
	out := reflect.New(v.Type())
	out.Elem().Set(v)
	return out.Interface().(Payload)
}

// HostRequest converts a negotiated request for local dispatch. The caller
// selects the offer by authenticated connection and agent, never from a body.
func HostRequest(body Payload, o Offer) (Payload, bool) {
	if !o.Valid() {
		return nil, false
	}
	p := pointer(body)
	if RequestsFast(p) && !o.Has("controls", "model.fast") {
		return nil, false
	}
	switch v := p.(type) {
	case *DeviceHello:
		return &device.Hello{DeviceID: v.DeviceID, After: v.After}, true
	case *PushRegister, *PushUnregister, *PushResolve:
		return p, o.SupportsExtension(p)
	case *SessionRead:
		q, ok := v.HostRequest(o)
		return &q, ok
	case *SessionList:
		q, ok := v.HostRequest(o)
		return &q, ok
	case *SessionHistory:
		q := &session.History{SessionID: v.SessionID, Before: v.Before, Limit: v.Limit, Wake: v.Wake,
			IncludeSteerPosition: o.Has("telemetry", "steer-position"),
			IncludeTiming:        o.Has("telemetry", "timing"), IncludeProcess: o.Has("telemetry", "process"), IncludeReplies: o.Has("telemetry", "replies")}
		return q, o.Has("controls", "session.history")
	case *StepsRead, *ContextRead, *ChangesRead,
		*session.PanelRead, *session.CommandsRead, *session.RunCommand, *session.WorkspaceRead:
		return p, o.SupportsExtension(p)
	case *AttachmentBegin:
		return p, o.acceptsUpload(v.Project)
	case *AttachmentChunk:
		return p, o.acceptsUpload(v.Project)
	case *AttachmentCancel:
		return p, o.acceptsUpload(v.Project)
	case *PermissionRead:
		q := &permission.Read{SessionID: v.SessionID, IncludeOrigin: o.Has("controls", "permission.origin"), IncludePlanExit: o.Has("controls", "permission.plan-exit")}
		return q, o.Has("controls", "permission.read") && !(q.IncludeOrigin && q.IncludePlanExit)
	case *PermissionSet:
		q, ok := v.HostRequest(o)
		return &q, ok
	case *ApprovalDecision:
		if !o.Has("approvals", "decision") {
			return nil, false
		}
		switch v.Choice {
		case "session":
			if !o.Has("approvals", "session-choice") {
				return nil, false
			}
		case "directory_session":
			if !o.Has("approvals", "scopes") {
				return nil, false
			}
			if v.DirectoryLevels > 0 && (!o.Has("approvals", "read-parents") && !o.Has("approvals", "write-parents")) {
				return nil, false
			}
		case "persistent":
			if !o.Has("approvals", "scopes") {
				return nil, false
			}
		}
		q, ok := v.HostRequest()
		return &q, ok
	case *session.Continue:
		return v, o.Has("recovery", "session.continue")
	case *session.Manage:
		return v, v.Valid() && o.Has("controls", "agent.route") && o.Has("controls", "session."+v.Action)
	case *session.Task:
		return v, o.Has("controls", "agent.route") && o.Has("controls", "session.task")
	case *session.Stop:
		if v.All && !o.Has("controls", "session.stop.all") || v.FromList && !o.Has("controls", "session.stop.preview") {
			return nil, false
		}
	case *session.Start:
		if v.Worktree != nil && !o.routedControl("session.worktree") {
			return nil, false
		}
		if len(v.LocalImages) != 0 || len(v.Attachments) > 0 && (!uploadTarget("", v.Project) || !o.acceptsUpload(v.Project)) {
			return nil, false
		}
		if v.Permission != "" && !o.Has("controls", "permission.start") {
			return nil, false
		}
		// First-message selections can also come from the ordinary model
		// catalog. They are not necessarily project-specific options.
		if !o.Has("controls", "message.start-options") &&
			(v.Model != "" && !o.Has("controls", "message.model") || v.Effort != "" && !o.Has("controls", "message.effort")) {
			return nil, false
		}
	case *message.Send:
		if len(v.LocalImages) != 0 || len(v.Attachments) > 0 && (!uploadTarget(v.SessionID, "") || !o.acceptsUpload("")) {
			return nil, false
		}
		if v.Model != "" && !o.Has("controls", "message.model") || v.Effort != "" && !o.Has("controls", "message.effort") {
			return nil, false
		}
	case *session.FileStream:
		return v, v.Valid() && o.Has("controls", "agent.route") && o.Has("controls", "session.file.read") && o.Has("controls", "session.file.stream")
	case *message.Steer:
		if len(v.LocalImages) != 0 || len(v.Attachments) > 0 &&
			(!uploadTarget(v.SessionID, "") || !o.acceptsUpload("") || !o.Has("attachments", "steer")) {
			return nil, false
		}
	case *session.FileRead, *session.PreviewStop, *model.Read, *model.Set, *question.Answer:
	default:
		return nil, false
	}
	return p, o.Has("controls", p.Kind())
}

func readAllowed(q session.Read, r ReadResult, o Offer) bool {
	if q.SessionID != r.SessionID() || !r.Valid() || r.More && !q.Follow ||
		q.Follow && (!o.Has("controls", "session.read") || !o.Has("controls", "session.stream") || !o.Has("controls", "agent.route")) {
		return false
	}
	if d := r.Delta; d != nil {
		if d.ReplyKey != "" && (!q.IncludeReplyKey || !o.Has("telemetry", "reply-key")) {
			return false
		}
		if d.PromptSuggestion != "" && (!q.IncludePromptSuggestion || !o.Has("telemetry", "prompt-suggestion") || !o.Has("controls", "agent.route")) {
			return false
		}
		if q.Follow && (!matchesCursor(q, *d) || r.More && q.TurnID != d.TurnID) {
			return false
		}
		return (!d.DesktopApprovalPending || q.IncludeDesktopApproval) && (!d.ApprovalExpired || q.IncludeApprovalExpiry) && (!d.ContinuationBlocked || q.IncludeContinuationState)
	}
	if r.Question != nil {
		return q.IncludeQuestion
	}
	a, ok := r.Approval.View()
	if !ok {
		return false
	}
	d := a.Details
	return q.IncludeApprovalDetails && (!a.HostManaged || q.IncludeHostLifetime) &&
		(!d.Scoped() || q.IncludeApprovalScopes) && (!d.AllowSession || q.IncludeSessionChoice) &&
		(d.SessionDirectory == "" || q.IncludeApprovalScopes) &&
		(d.Operation != "network" || q.IncludeNetwork) && (d.Operation != "command_file_write" || q.IncludeCommandFile) &&
		(d.Operation != "replace" && d.Operation != "patch" || q.IncludeChanges)
}

// HostReply maps the result of a previously validated HostRequest.
// For device.hello pass the peer's offer; all other calls use the per-agent
// intersection. Adapter output must already have passed daemon projection.
func HostReply(request, reply Payload, o Offer) (Payload, bool) {
	q := pointer(request)
	if q == nil || !o.Valid() {
		return nil, false
	}
	p := pointer(reply)
	if p == nil {
		return nil, false
	}
	if r, ok := p.(*session.Result); ok {
		return p, matchingResult(q, r, o)
	}
	switch v := q.(type) {
	case *device.Hello:
		s, ok := p.(*device.Snapshot)
		if !ok {
			return nil, false
		}
		result, ok := HostSnapshot(*s, o)
		return &result, ok
	case *session.Read:
		r, ok := HostReadResult(v.SessionID, p)
		return &r, ok && readAllowed(*v, r, o)
	}
	if !o.Has("controls", "model.fast") {
		p = withoutFast(p)
	}
	p = projectActions(p, o)
	return p, matching(q, p, o)
}

// Recaps are still useful without task controls. Preserve their contents
// and only copy the affected rows, including their nested task lists.
func projectActions(p Payload, o Offer) Payload {
	switch v := p.(type) {
	case *session.Snapshot:
		return projectSessionActions(v, o)
	case *session.Panel:
		out := ProjectPanel(*v, o.Has("controls", "session.history"), o.Has("controls", "message.send"))
		return &out
	case *session.Page:
		tasks := o.Has("controls", "session.task") && o.Has("controls", "agent.route")
		replies := o.Has("telemetry", "replies")
		keys := o.Has("telemetry", "reply-key")
		positions := o.Has("telemetry", "steer-position")
		if tasks && replies && keys && positions {
			return p
		}
		var out *session.Page
		for i, e := range v.Entries {
			stripActions := !tasks && e.Progress != nil && slices.ContainsFunc(e.Progress.Tasks, func(task session.SuggestedTask) bool { return len(task.Actions) > 0 })
			stripReplies := !replies && len(e.Replies) > 0
			stripKey := !keys && e.ReplyKey != ""
			stripPosition := !positions && e.Steer != nil
			if !stripActions && !stripReplies && !stripKey && !stripPosition {
				continue
			}
			if out == nil {
				copyPage := *v
				copyPage.Entries = slices.Clone(v.Entries)
				out = &copyPage
			}
			if stripKey {
				out.Entries[i].ReplyKey = ""
			}
			if stripPosition {
				out.Entries[i].Steer = nil
			}
			if stripReplies {
				out.Entries[i].Replies = nil
			}
			if !stripActions {
				continue
			}
			progress := *e.Progress
			progress.Tasks = slices.Clone(e.Progress.Tasks)
			for j := range progress.Tasks {
				progress.Tasks[j].Actions = nil
			}
			out.Entries[i].Progress = &progress
		}
		if out != nil {
			return out
		}
	}
	return p
}

// ProjectPanel narrows each authorized destination to the available chat
// controls. Both the live adapter and the negotiated link apply this check.
func ProjectPanel(s session.Panel, history, send bool) session.Panel {
	s.Items = slices.Clone(s.Items)
	for i := range s.Items {
		item := &s.Items[i]
		item.CanOpen = item.CanOpen && history
		item.CanSend = item.CanSend && item.CanOpen && send
		if !item.CanOpen {
			item.SessionID, item.Project = "", ""
		}
	}
	return s
}

// Catalogs can be shared between phones. Only publish actions offered on this
// authenticated route, without changing another phone's snapshot.
func projectSessionActions(s *session.Snapshot, o Offer) *session.Snapshot {
	out := *s
	if !o.Has("controls", "permission.start") || !o.Has("controls", "session.start") {
		out.Projects = slices.Clone(s.Projects)
		for i := range out.Projects {
			out.Projects[i].StartPermissions = nil
		}
	}
	archive := o.Has("controls", "agent.route") && o.Has("controls", "session.archive")
	del := o.Has("controls", "agent.route") && o.Has("controls", "session.delete")
	rename := o.Has("controls", "agent.route") && o.Has("controls", "session.rename")
	pending := s.Agent == "cc" && o.Has("controls", "agent.route") && o.Has("recovery", "session.delete-pending")
	if !archive || !del || !rename || !pending {
		out.Sessions = slices.Clone(s.Sessions)
		for i := range out.Sessions {
			row := &out.Sessions[i]
			row.CanArchive = row.CanArchive && archive
			row.CanDelete = row.CanDelete && del
			row.CanRename = row.CanRename && rename
			if !pending {
				row.DeletePending = nil
			}
		}
	}
	return &out
}

// ClientReply maps a correlated reply into a local view using the same HostRequest.
func ClientReply(request, reply Payload, o Offer) (Payload, bool) {
	q := pointer(request)
	if q == nil || !o.Valid() {
		return nil, false
	}
	p := pointer(reply)
	if p == nil {
		return nil, false
	}
	if r, ok := p.(*session.Result); ok {
		return p, matchingResult(q, r, o)
	}
	p = projectActions(p, o)
	switch v := q.(type) {
	case *device.Hello:
		s, ok := p.(*DeviceSnapshot)
		if !ok {
			return nil, false
		}
		negotiated := Negotiate(o, s.Offer)
		out := &device.Snapshot{Push: negotiated.Push.Features, Agents: make([]device.Agent, len(s.Agents))}
		if len(s.LAN) > 0 {
			if !negotiated.Has("controls", "device.lan") || !device.ValidLAN(s.LAN) {
				return nil, false
			}
			out.LAN = slices.Clone(s.LAN)
		}
		now := time.Now().Unix()
		for i, a := range s.Agents {
			offer := Negotiate(o, a.Offer).ForAgent(a.Name)
			out.Agents[i] = device.Agent{Name: a.Name, Available: a.Available, Capabilities: offer.Capabilities()}
			if offer.Has("telemetry", "usage") {
				out.Agents[i].Usage = a.Usage.Current(now)
			}
		}
		return out, out.Valid()
	case *session.Read:
		r, ok := p.(*ReadResult)
		if !ok || !readAllowed(*v, *r, o) {
			return nil, false
		}
		if r.Delta != nil {
			return r.Delta, true
		}
		if r.Question != nil {
			return r.Question, true
		}
		a, ok := r.Approval.View()
		return &a, ok
	}
	return p, matching(q, p, o)
}

// These operations have scoped success payloads. A generic receipt may
// report a failure, but cannot substitute for the expected result.
func matchingResult(q Payload, r *session.Result, o Offer) bool {
	switch v := q.(type) {
	case *session.PanelRead, *session.CommandsRead, *session.RunCommand, *session.WorkspaceRead:
		return !r.Accepted && o.SupportsExtension(q)
	case *session.Start:
		return v.Worktree == nil || !r.Accepted && o.routedControl("session.worktree")
	}
	return true
}

func matching(q, p Payload, o Offer) bool {
	switch v := q.(type) {
	case *PushResolve:
		_, ok := p.(*PushTarget)
		return ok && o.SupportsExtension(q)
	case *StepsRead:
		r, ok := p.(*SessionSteps)
		return ok && o.Has("telemetry", "step") && r.SessionID == v.SessionID && r.TurnID == v.TurnID
	case *ContextRead:
		r, ok := p.(*SessionContext)
		return ok && o.Has("telemetry", "context") && r.SessionID == v.SessionID
	case *ChangesRead:
		r, ok := p.(*SessionChanges)
		return ok && o.Has("telemetry", "changes") && v.Matches(*r)
	case *session.PanelRead:
		r, ok := p.(*session.Panel)
		return ok && o.SupportsExtension(q) && r.SessionID == v.SessionID && r.Project == v.Project
	case *session.CommandsRead:
		r, ok := p.(*session.Commands)
		return ok && o.SupportsExtension(q) && r.SessionID == v.SessionID && r.Project == v.Project
	case *session.RunCommand:
		r, ok := p.(*session.CommandResult)
		return ok && o.SupportsExtension(q) && r.SessionID == v.SessionID && r.Project == v.Project && r.ID == v.ID && v.SideChat == (r.SideSessionID != "")
	case *session.WorkspaceRead:
		r, ok := p.(*session.Workspace)
		return ok && o.SupportsExtension(q) && r.Agent == v.Agent && r.Project == v.Project
	case *session.List:
		r, ok := p.(*session.Snapshot)
		return ok && r.Agent == v.Agent
	case *session.Start:
		r, ok := p.(*session.Snapshot)
		return ok && (v.Worktree == nil || o.routedControl("session.worktree")) &&
			r.Agent == v.Agent && len(r.Sessions) == 1 && r.Sessions[0].Project == v.Project
	case *session.FileRead:
		r, ok := p.(*session.FileBlock)
		return ok && o.Has("controls", "session.file.read") && v.Matches(*r)
	case *session.FileStream:
		r, ok := p.(*session.FileStreamHead)
		return ok && o.Has("controls", "session.file.stream") && v.Matches(*r)
	case *session.History:
		r, ok := p.(*session.Page)
		return ok && r.SessionID == v.SessionID
	case *session.PreviewStop:
		r, ok := p.(*session.StopTarget)
		return ok && r.SessionID == v.SessionID
	case *permission.Read:
		r, ok := p.(*permission.Snapshot)
		return ok && r.SessionID == v.SessionID
	case *permission.Set:
		r, ok := p.(*permission.Snapshot)
		return ok && r.SessionID == v.SessionID
	case *model.Read:
		r, ok := p.(*model.Snapshot)
		return ok && r.SessionID == v.SessionID
	case *model.Set:
		r, ok := p.(*model.Snapshot)
		return ok && r.SessionID == v.SessionID && (v.Fast == nil || r.Fast != nil && *v.Fast == *r.Fast)
	}
	return false
}
