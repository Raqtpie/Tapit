package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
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

type predictionTarget struct {
	agent string
	session.Predict
}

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

	// Only claim a command after its last local check, immediately before
	// entering the adapter. An uncertain adapter receipt must stay claimed.
	duplicate := session.Result{Code: "duplicate_or_revoked"}
	claim := func() bool {
		return f.ID != "" && ctx.Err() == nil && db != nil && db.ClaimCommand(ctx, link, f.ID) == nil
	}
	run := func(call func() error) protocol.Payload {
		if !claim() {
			return duplicate
		}
		if err := call(); err != nil {
			return commandFailure(f.Body, err)
		}
		return session.Result{Accepted: true, Code: "submitted"}
	}

	switch v := f.Body.(type) {
	case *protocol.AttachmentBegin:
		if f.uploads != nil && uploadAgent(name) && hasCapability(a, uploadCommand(v.Project)) {
			return uploadReceipt(f.uploads.begin(name, *v))
		}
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
	case *session.RunCommand:
		handler, ok := a.(agents.CommandHandler)
		if !ok || !hasCapability(a, "session.commands") {
			return denied
		}
		if !claim() {
			return duplicate
		}
		res, err := handler.RunCommand(ctx, *v)
		if err == nil && res.SessionID == v.SessionID && res.Project == v.Project && res.ID == v.ID && res.Valid() {
			return res
		}
		return failedReceipt(v)
	case *session.Predict:
		predictor, ok := a.(agents.Predictor)
		if !ok || !hasCapability(a, "session.predict") {
			return denied
		}
		if !claim() {
			return duplicate
		}
		// Request IDs are per phone. Also prevent two phones from spending
		// model calls on the same turn at once, without sharing a reply.
		key := predictionTarget{name, *v}
		if _, busy := r.predictions.LoadOrStore(key, struct{}{}); busy {
			return duplicate
		}
		defer r.predictions.Delete(key)
		if res, err := predictor.Predict(ctx, *v); err == nil && res.SessionID == v.SessionID && res.Project == v.Project && res.TurnID == v.TurnID && res.Valid() {
			return res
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
	case *session.List:
		if v.Agent != name {
			return denied
		}
		if v.PrepareStart {
			if name != "cc" || !hasCapability(a, "session.prepare-start") {
				return denied
			}
			if !claim() {
				return duplicate
			}
		}
		if res, err := a.List(ctx, *v); err == nil && res.Agent == name {
			if !v.IncludeStartDefault || v.Offset != 0 {
				res.StartDefault = nil
			}
			if !v.IncludeStartModels || !v.IncludeStartRecovery {
				res.Projects = slices.Clone(res.Projects)
				for i := range res.Projects {
					if !v.IncludeStartModels {
						res.Projects[i].StartModels = nil
					}
					if !v.IncludeStartRecovery {
						res.Projects[i].CanPrepare = false
					}
				}
			}
			res.Sessions = slices.Clone(res.Sessions)
			res.PrepareActivity(*v, time.Now().UnixMilli())
			if res.Valid() {
				return res
			}
		}
	case *session.FileRead:
		if owner, ok := a.(agents.FileAuthority); ok {
			if out, ok := f.files.read(ctx, name, owner, *v); ok {
				return out
			}
		}
		return denied
	case *session.History:
		if v.Wake {
			if name != "cc" {
				return denied
			}
			if !claim() {
				return duplicate
			}
		}
		q := *v
		q.Reader = link.DeviceID
		if res, err := a.History(ctx, q); err == nil && res.SessionID == q.SessionID && res.Valid() {
			res.Entries = slices.Clone(res.Entries)
			res.PrepareTiming(q.IncludeTiming)
			f.files.register(name, &res)
			return res
		}
	case *session.PreviewStop:
		return previewReply(ctx, a, v.SessionID)
	case *session.Read:
		if v.Follow && !hasCapability(a, "session.read") {
			return denied
		}
		return readReply(ctx, a, name, *v)
	case *model.Set:
		setter, ok := a.(agents.ModelWriter)
		if !ok {
			return denied
		}
		if !claim() {
			return duplicate
		}
		res, e := setter.SetModelSettings(ctx, *v)
		if e == nil && res.SessionID == v.SessionID && res.Valid() && res.Model == v.Model && (v.Effort == "" || res.Effort == v.Effort) &&
			(v.Fast == nil || res.Fast != nil && *v.Fast == *res.Fast) {
			return res
		}
		if errors.Is(e, agents.ErrDesktopConfirmation) {
			return session.Result{Code: "desktop_confirmation"}
		}
		return session.Result{Code: "model_unconfirmed"}
	case *permission.Set:
		setter, ok := a.(agents.PermissionWriter)
		if !ok || (v.ResetToDefault || v.IncludeOrigin) && name != "agy" {
			return denied
		}
		q := *v
		q.Reader = planExitReader(a, name, link, q.IncludePlanExit)
		if q.IncludePlanExit && q.Reader == "" {
			return denied
		}
		if !claim() {
			return duplicate
		}
		res, err := setter.SetPermissions(ctx, q)
		if err == nil && res.SessionID == q.SessionID && res.Valid() && permissionModeMatches(q, res.Mode) {
			return permissionReply(res, q.IncludePlanExit)
		}
		if errors.Is(err, agents.ErrDesktopConfirmation) {
			return session.Result{Code: "desktop_confirmation"}
		}
		return session.Result{Code: "permission_unconfirmed"}
	case *session.Start:
		if v.Agent != name || len(v.LocalImages) != 0 {
			return denied
		}
		if v.Worktree != nil {
			if _, ok := workspaceReader(a, liveCapabilities(a)); !ok {
				return session.Result{Code: "start_not_dispatched"}
			}
		}
		if v.Permission != "" && !hasCapability(a, "permission.start") {
			return session.Result{Code: "start_not_dispatched"}
		}
		q := *v
		var files uploadBatch
		if len(v.Attachments) != 0 {
			if !uploadAgent(name) || !hasCapability(a, "session.start") {
				return denied
			}
			files = f.uploads.take(ctx, name, "", v.Project, v.Attachments, v.Text)
			if files == nil {
				return denied
			}
			q.Attachments = nil
			q.Text, q.LocalImages = files.prompt(name, v.Text)
		}
		if !claim() {
			files.discard()
			return duplicate
		}
		result, e := a.Start(ctx, q)
		if errors.Is(e, agents.ErrStartNotDispatched) {
			files.discard()
			return session.Result{Code: "start_not_dispatched"}
		}
		if e == nil && result.Project == v.Project {
			res := session.Snapshot{Agent: name, Sessions: []session.Info{result}}
			if res.Valid() {
				files.retain(name, result.ID)
				return res
			}
		}
		files.retain(name, "")
		return session.Result{Code: "creation_not_confirmed"}
	case *session.Task:
		handler, ok := a.(agents.TaskHandler)
		if !ok || name != "cc" || !hasCapability(a, "session.task") {
			return denied
		}
		return run(func() error { return handler.Task(ctx, *v) })
	case *session.Manage:
		manager, ok := a.(agents.SessionManager)
		if !ok || !v.Valid() || !hasCapability(a, "session."+v.Action) {
			return denied
		}
		return run(func() error {
			if err := manager.Manage(ctx, *v); err != nil {
				return err
			}
			if v.Action != "rename" {
				f.files.forget(name, v.SessionID)
			}
			return nil
		})
	case *message.Send, *message.Steer:
		// Consume uploads once, just before dispatch. Never convert a stale
		// turn-bound steer into a normal send.
		var sid, text string
		var ids, images []string
		var submit func(string, []string) error
		switch msg := v.(type) {
		case *message.Steer:
			steering, ok := a.(agents.TurnSteerer)
			if !ok || !hasCapability(a, "message.steer") || len(msg.LocalImages) != 0 {
				return denied
			}
			sid, text, ids = msg.SessionID, msg.Text, msg.Attachments
			submit = func(prompt string, images []string) error {
				q := *msg
				q.Attachments, q.Text, q.LocalImages = nil, prompt, images
				return steering.Steer(ctx, q)
			}
		case *message.Send:
			if msg.Suggestion != "" && name != "cc" || len(msg.LocalImages) != 0 {
				return denied
			}
			sid, text, ids = msg.SessionID, msg.Text, msg.Attachments
			submit = func(prompt string, images []string) error {
				q := *msg
				q.Attachments, q.Text, q.LocalImages = nil, prompt, images
				return a.Send(ctx, q)
			}
		}
		var files uploadBatch
		if len(ids) != 0 {
			if !uploadAgent(name) || !hasCapability(a, "message.send") {
				return denied
			}
			files = f.uploads.take(ctx, name, sid, "", ids, text)
			if files == nil {
				return denied
			}
			text, images = files.prompt(name, text)
		}
		if !claim() {
			files.discard()
			return duplicate
		}
		if err := submit(text, images); err != nil {
			if errors.Is(err, agents.ErrTurnBusy) || errors.Is(err, agents.ErrPromptNotSubmitted) {
				files.discard()
			} else {
				files.retain(name, "")
			}
			return commandFailure(f.Body, err)
		}
		files.retain(name, sid)
		return session.Result{Accepted: true, Code: "submitted"}
	case *session.Stop:
		if v.All && name != "codex" && name != "agy" && name != "cc" {
			return denied
		}
		q := *v
		if q.FromList {
			target, ok := stopTarget(ctx, a, q.SessionID)
			if !ok || target.Target != q.Target {
				return session.Result{Code: "stop_unavailable"}
			}
			q.FromList = false
		}
		return run(func() error { return a.Stop(ctx, q) })
	case *session.Continue:
		return run(func() error { return a.Continue(ctx, *v) })
	case *approval.Decision:
		if !approvalChoiceEnabled(a, name, v.Choice) {
			return denied
		}
		return run(func() error { return a.Decide(ctx, *v) })
	case *question.Answer:
		if handler, ok := a.(agents.QuestionAnswerer); ok {
			return run(func() error { return handler.Answer(ctx, *v) })
		}
	}
	return denied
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

func permissionModeMatches(q permission.Set, mode string) bool {
	if mode == q.Mode {
		return true
	}
	// Only explicit confirmation can return the mode restored by Desktop.
	if q.PlanExit == "confirm" {
		switch mode {
		case "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions":
			return true
		}
	}
	return false
}

func commandFailure(body protocol.Payload, err error) session.Result {
	switch body.(type) {
	case *message.Send, *session.Continue, *message.Steer:
		if _, send := body.(*message.Send); send && errors.Is(err, agents.ErrTurnBusy) {
			return session.Result{Code: "turn_busy"}
		}
		if _, resume := body.(*session.Continue); resume && errors.Is(err, agents.ErrContinuationUnavailable) {
			return session.Result{Code: "continuation_unavailable"}
		}
		if errors.Is(err, agents.ErrPromptNotSubmitted) {
			return session.Result{Code: "prompt_not_submitted"}
		}
	case *question.Answer:
		if errors.Is(err, agents.ErrQuestionUnavailable) {
			return session.Result{Code: "question_unavailable"}
		}
	case *approval.Decision:
		if errors.Is(err, agents.ErrApprovalUnavailable) {
			return session.Result{Code: "approval_unavailable"}
		}
	}
	return session.Result{Code: "rejected_or_unknown"}
}

func supportsCCContinuation(name string, caps []string) bool {
	return name == "cc" && slices.Contains(caps, "session.read") && slices.Contains(caps, "session.continue")
}

func snapshot(ctx context.Context, adapters agents.Registry) device.Snapshot {
	result := device.Snapshot{Agents: []device.Agent{}}
	for _, adapter := range adapters {
		if client, err := adapter.Open(ctx); err == nil && client != nil {
			defer client.Close()
			if c, ok := client.(agents.CapabilityProvider); ok {
				caps := slices.Clone(c.Capabilities())
				_, worktrees := workspaceReader(client, caps)
				// A capability label alone cannot make an optional adapter
				// operation callable, even on a previously connected host.
				caps = slices.DeleteFunc(caps, func(cap string) bool {
					var implemented bool
					switch cap {
					case "session.stream", "attachment.chunks", "attachment.steer":
						// The link owns this feature. Derive it from live reads below.
						return true
					case "session.step":
						_, implemented = client.(agents.StepReader)
					case "session.context":
						_, implemented = client.(agents.ContextReader)
					case "session.changes":
						_, implemented = client.(agents.ChangesReader)
					case "session.panel":
						_, implemented = client.(agents.PanelReader)
					case "session.commands":
						_, implemented = client.(agents.CommandHandler)
					case "session.predict":
						_, implemented = client.(agents.Predictor)
					case "session.worktree":
						implemented = worktrees
					case "message.steer":
						_, implemented = client.(agents.TurnSteerer)
					case "session.task":
						_, implemented = client.(agents.TaskHandler)
						implemented = implemented && adapter.Name() == "cc"
					case "session.archive", "session.delete", "session.rename":
						_, implemented = client.(agents.SessionManager)
					default:
						return false
					}
					return !implemented
				})
				if supportsCCContinuation(adapter.Name(), caps) {
					for _, feature := range []string{"approval.expiry", "session.continuation-state"} {
						if !slices.Contains(caps, feature) {
							caps = append(caps, feature)
						}
					}
				}
				if _, ok := client.(agents.FileAuthority); ok && slices.Contains(caps, "session.history") {
					caps = append(caps, "session.file.read", "session.file.stream")
				}
				if !slices.Contains(caps, "agent.route") {
					caps = append(caps, "agent.route")
				}
				if uploadAgent(adapter.Name()) && (slices.Contains(caps, "message.send") || slices.Contains(caps, "session.start")) {
					caps = append(caps, "attachment.chunks")
					if slices.Contains(caps, "message.send") && slices.Contains(caps, "message.steer") {
						caps = append(caps, "attachment.steer")
					}
				}
				if slices.Contains(caps, "session.read") && !slices.Contains(caps, "session.stream") {
					caps = append(caps, "session.stream")
				}
				if slices.Contains(caps, "approval.decision") {
					if (adapter.Name() == "codex" || slices.Contains(caps, "approval.scopes")) && !slices.Contains(caps, "approval.session-choice") {
						caps = append(caps, "approval.session-choice")
					}
					for _, feature := range []string{"approval.details", "approval.host-lifetime", "approval.changes"} {
						if !slices.Contains(caps, feature) {
							caps = append(caps, feature)
						}
					}
				}
				if slices.Contains(caps, "session.start") && !slices.Contains(caps, "session.title") {
					caps = append(caps, "session.title")
				}
				if slices.Contains(caps, "session.stop") && slices.Contains(caps, "session.read") && !slices.Contains(caps, "session.stop.preview") {
					caps = append(caps, "session.stop.preview")
				}
				if slices.Contains(caps, "session.list") && !slices.Contains(caps, "session.activity") {
					caps = append(caps, "session.activity")
				}
				if slices.Contains(caps, "session.history") && !slices.Contains(caps, "session.timing") {
					caps = append(caps, "session.timing")
				}
				result.Agents = append(result.Agents, device.Agent{Name: adapter.Name(), Available: true, Capabilities: caps})
			}
		} else if installed, ok := adapter.(agents.ConfiguredAdapter); ok && installed.Configured() {
			// Report an offline installation without exposing a project, a
			// session, or stale capabilities. A disconnect removes the hint.
			result.Agents = append(result.Agents, device.Agent{Name: adapter.Name(), Available: false, Capabilities: []string{}})
		}
	}
	return result
}
