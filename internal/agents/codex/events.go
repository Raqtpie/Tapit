package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/internal/display"
	"tapit/protocol/approval"
	"tapit/protocol/message"
)

type request struct {
	loading      *approvalInput
	fileChange   bool
	id           json.RawMessage
	msg          approval.Request
	files        []checkedFile
	directory    *directoryGrant
	ruleSource   json.RawMessage
	allowSession bool
	negative     string
	used         bool
}
type notification struct {
	Diff                                                     string
	TokenUsage                                               usageFields
	StartedAtMS, CompletedAtMS                               int64
	SummaryIndex                                             *int
	Changes                                                  []fileChange
	Questions                                                []inputQuestion
	ThreadID, TurnID, ItemID, Delta                          string
	Turn                                                     turn
	Item                                                     item
	RequestID                                                json.RawMessage
	Kind, Command, Cwd, GrantRoot, EnvironmentID, ApprovalID string
	NetworkApprovalContext, AdditionalPermissions            *json.RawMessage
	AvailableDecisions                                       []json.RawMessage
}

// Apply lifecycle events in wire order. The caller runs any returned disk work
// outside the receive loop, after the client mutex has been released.
func (c *client) event(raw packet) (work func()) {
	// Ignore login, hidden reasoning, and unrelated tool events.
	switch raw.Method {
	case "account/updated":
		// The account can change without reconnecting. Ignore the payload
		// and leave approval and question references bound to c.instance.
		if len(raw.ID) == 0 {
			c.mu.Lock()
			c.usageSource = uuid.NewString()
			for _, s := range c.states {
				s.promptHint = ""
			}
			c.mu.Unlock()
		}
		return
	case "thread/prediction/updated":
		if len(raw.ID) == 0 {
			c.observePromptSuggestion(raw.Params)
		}
		return
	case "turn/plan/updated":
		c.observePanelPlan(raw.Params)
		return
	case "thread/settings/updated":
		c.observeSettings(raw.Params)
		return
	case "item/commandExecution/requestApproval", "item/permissions/requestApproval", "item/fileChange/requestApproval":
		if !approvalRPC(raw) {
			return
		}
	case "thread/tokenUsage/updated", "turn/diff/updated", "item/reasoning/summaryTextDelta",
		"turn/started", "turn/completed", "item/started", "item/completed", "item/agentMessage/delta", "item/tool/requestUserInput", "item/fileChange/patchUpdated", "serverRequest/resolved", "thread/closed", "thread/archived", "thread/deleted":
	default:
		return
	}
	var ev notification
	if json.Unmarshal(raw.Params, &ev) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.states[ev.ThreadID]
	if s == nil {
		return
	}
	switch raw.Method {
	case "turn/diff/updated":
		if ev.TurnID != "" && ev.TurnID == s.turnID {
			s.telemetry.changes.aggregate(ev.Diff)
		}
		return
	case "thread/tokenUsage/updated":
		if ev.TurnID != "" && (ev.TurnID == s.turnID || s.replaying && s.turnID == "") {
			ev.TokenUsage.turn = ev.TurnID
			s.telemetry.usage = ev.TokenUsage
		}
		return
	case "item/reasoning/summaryTextDelta":
		if s.status == "running" && ev.TurnID == s.turnID {
			s.telemetry.summaryDelta(ev)
		}
		return
	case "thread/closed", "thread/archived", "thread/deleted":
		delete(c.states, ev.ThreadID)
	case "turn/started":
		s.reviewCandidate, s.pendingReview = s.pendingReview, ""
		s.policy.revision = ""
		s.policy.idle = false
		s.syncTurn(ev.Turn)
	case "turn/completed":
		if s.turnID == "" || s.turnID == ev.Turn.ID {
			s.pendingReview, s.reviewCandidate = "", ""
			s.syncTurn(ev.Turn)
			s.policy.checked = time.Time{}
		}
	case "serverRequest/resolved":
		s.questions = slices.DeleteFunc(s.questions, func(r *pendingQuestion) bool { return string(r.id) == string(ev.RequestID) })
		s.pending = slices.DeleteFunc(s.pending, func(r *request) bool { return string(r.id) == string(ev.RequestID) })
		s.deferred = slices.DeleteFunc(s.deferred, func(r approvalInput) bool { return string(r.packet.ID) == string(ev.RequestID) })
	default:
		if ev.TurnID == "" {
			return
		}
		// Inline review can announce a transient ID in turn/started. The
		// enteredReviewMode marker and the following user item both carry
		// the durable review ID. Require both, in this thread, around one
		// start. Never accept an unrelated completion or rebind an approval.
		if raw.Method == "item/started" && ev.Item.Type == "enteredReviewMode" &&
			(s.status != "running" || s.turnID == ev.TurnID) {
			s.pendingReview = ev.TurnID
		} else if raw.Method == "item/started" {
			if s.reviewCandidate == ev.TurnID && ev.Item.Type == "userMessage" && s.status == "running" &&
				s.turnID != ev.TurnID && s.item == "" && len(s.pending)+len(s.questions)+len(s.deferred) == 0 {
				s.syncTurn(turn{ID: ev.TurnID, Status: "inProgress"})
			}
			s.reviewCandidate, s.pendingReview = "", ""
		}
		if s.turnID == "" {
			s.syncTurn(turn{ID: ev.TurnID, Status: "inProgress"})
		}
		if ev.TurnID != s.turnID || s.status != "running" {
			return
		}
		switch raw.Method {
		case "item/fileChange/patchUpdated":
			c.changePreview(s, ev.ThreadID, item{Type: "fileChange", ID: ev.ItemID, Changes: ev.Changes})
		case "item/tool/requestUserInput":
			c.receiveQuestion(s, raw, ev)
		case "item/started", "item/completed":
			i := ev.Item
			if i.StartedAtMS == 0 {
				i.StartedAtMS = ev.StartedAtMS
			}
			if i.CompletedAtMS == 0 {
				i.CompletedAtMS = ev.CompletedAtMS
			}
			s.observeItem(i, raw.Method == "item/completed")
			if raw.Method == "item/completed" || i.Type == "userMessage" {
				s.asyncItem(c.instance, ev.ThreadID, i)
			}
			if i.Type == "fileChange" {
				c.changePreview(s, ev.ThreadID, i)
			}
			if i.Type == "agentMessage" && !i.asyncQuestion() && i.Text != "" {
				s.replaceReply(i, raw.Method == "item/completed")
			}
			if raw.Method == "item/completed" {
				s.questions = slices.DeleteFunc(s.questions, func(r *pendingQuestion) bool { return !r.async && r.card.CallID == i.ID })
				s.pending = slices.DeleteFunc(s.pending, func(r *request) bool { return r.msg.CallID == i.ID })
				s.deferred = slices.DeleteFunc(s.deferred, func(r approvalInput) bool { return r.event.ItemID == i.ID })
			}
		case "item/agentMessage/delta":
			s.appendReply(ev.ItemID, ev.Delta)
		default:
			if s.replaying && raw.Method == "item/fileChange/requestApproval" {
				if len(s.deferred) < 12 {
					s.deferred = append(s.deferred, approvalInput{packet: raw, event: ev})
				}
				return
			}
			c.enqueueApproval(s, raw, ev)
		}
	}
	return c.reviewWork(s)
}

// The optional server notification identifies the turn the suggestion was
// based on. It must never cause a thread lookup, a resume or a model request.
func (c *client) observePromptSuggestion(params json.RawMessage) {
	var event struct {
		ThreadID     string
		SourceTurnID string
		Result       struct {
			Type string
			Text *string
		}
	}
	if json.Unmarshal(params, &event) != nil || event.SourceTurnID == "" || event.SourceTurnID == "idle" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.states[event.ThreadID]
	if s == nil || s.turnID != event.SourceTurnID {
		return
	}
	s.promptHint = ""
	result := event.Result
	if result.Type != "completed" || result.Text == nil || s.status != "completed" && s.status != "running" ||
		!message.ValidPromptSuggestion(*result.Text) || !display.SafeText(*result.Text) {
		return
	}
	s.promptHint = *result.Text
	s.promptUntil = time.Now().Add(30 * time.Second)
}

func absent(file string) bool { _, err := os.Lstat(file); return os.IsNotExist(err) }
func (c *client) approval(proj project, i item, p packet, v notification) *request {
	// A checkout is a conversation target only. Command, network and file
	// approvals granted to its original directory stay with that directory.
	if proj.worktreeRoot != "" {
		return nil
	}
	// An existing Desktop thread can run outside the registered roots.
	// Its working directory must not become a new file approval root.
	if proj.inferred() || proj.detached && (p.Method != "item/commandExecution/requestApproval" || v.AdditionalPermissions != nil) {
		return nil
	}
	ref := approval.Ref{SessionID: prefix + v.ThreadID, TurnID: v.TurnID, InstanceID: c.instance, CallID: v.ItemID, ApprovalID: uuid.NewString()}
	r := &request{id: p.ID, msg: approval.Request{Ref: ref, HostManaged: true}}
	var op, label, content string
	negative := "decline"
	switch p.Method {
	case "item/permissions/requestApproval":
		g := directoryOffer(c.cfg, proj, p.Params)
		if g == nil {
			return nil
		}
		r.directory = g
		r.msg.Details = &approval.Details{Operation: "directory_" + g.access, TargetKind: "directory", Target: g.path, Negative: "decline", AllowSession: true}
		if !r.msg.Valid() {
			return nil
		}
		return r
	case "item/commandExecution/requestApproval":
		if (v.Kind != "" && v.Kind != "command") || v.GrantRoot != "" || (v.EnvironmentID != "" && v.EnvironmentID != "local") || len(v.Command) > 5000 {
			return nil
		}
		if v.AdditionalPermissions != nil && (v.NetworkApprovalContext != nil || v.AvailableDecisions == nil) {
			return nil
		}
		if v.NetworkApprovalContext != nil {
			if !c.cfg.NetworkApprovals || v.AvailableDecisions == nil || v.Cwd != "" && v.Cwd != proj.Dir {
				return nil
			}
		} else if !c.cfg.Commands || v.Cwd != proj.Dir || v.Command == "" {
			return nil
		}
		if v.AvailableDecisions != nil {
			has := func(name string) bool {
				return slices.ContainsFunc(v.AvailableDecisions, func(x json.RawMessage) bool { return string(x) == name })
			}
			if !has(`"decline"`) && has(`"cancel"`) {
				negative = "cancel"
			}
			r.allowSession = v.AdditionalPermissions == nil && c.cfg.SessionApprovals && has(`"acceptForSession"`)
			if !has(`"accept"`) || (!has(`"decline"`) && !has(`"cancel"`)) {
				return nil
			}
		}
		if v.AdditionalPermissions != nil {
			if c.cfg.CommandFileRoot == "" || c.cfg.CommandFileRoot != proj.Dir || proj.general() || !proj.valid() ||
				v.Kind != "command" || v.EnvironmentID != "local" || v.ApprovalID != "" {
				return nil
			}
			file, ok := commandFile(proj.Dir, *v.AdditionalPermissions)
			if !ok {
				return nil
			}
			r.msg.Details = &approval.Details{Operation: "command_file_write", TargetKind: "file", Target: file.name, Content: v.Command, Negative: negative}
			if !r.msg.Valid() {
				return nil
			}
			r.files, r.negative = []checkedFile{file}, negative
			return r
		}
		if v.NetworkApprovalContext != nil {
			var target struct{ Host, Protocol string }
			if json.Unmarshal(*v.NetworkApprovalContext, &target) != nil {
				return nil
			}
			r.msg.Details = &approval.Details{Operation: "network", TargetKind: "host", Target: target.Host, NetworkProtocol: target.Protocol, Content: v.Command, Negative: negative, AllowSession: r.allowSession}
			if !r.msg.Valid() {
				return nil
			}
			r.negative = negative
			return r
		}
		// There is no explicit sandbox boolean in the native envelope.
		// Never parse the model-authored reason as a permission bit.
		var rule []string
		if c.cfg.PersistentApprovals && !proj.general() && !proj.detached {
			rule, _ = commandRule(p.Params)
		}
		if len(rule) != 0 || c.cfg.OutsideSandbox {
			if v.Kind != "command" || v.EnvironmentID != "local" || v.AvailableDecisions == nil {
				return nil
			}
			d := &approval.Details{Operation: "command", TargetKind: "project", Target: proj.Name, Content: v.Command, Negative: negative,
				AllowSession: r.allowSession, OutsideSandbox: c.cfg.OutsideSandbox}
			if len(rule) != 0 {
				d.PersistentArgv, d.PersistentScope = rule, "user"
				r.ruleSource = slices.Clone(p.Params)
			}
			r.msg.Details, r.negative = d, negative
			if !r.msg.Valid() {
				return nil
			}
			return r
		}
		op, label, content = "command", proj.Name, v.Command
	case "item/fileChange/requestApproval":
		if v.GrantRoot != "" || v.AdditionalPermissions != nil || v.NetworkApprovalContext != nil || (v.EnvironmentID != "" && v.EnvironmentID != "local") {
			return nil
		}
		r.fileChange = true
		if i.ID != v.ItemID {
			return nil
		}
		// A simple create uses the write grant even when both roots are
		// enabled. A separate edit grant must not widen it.
		plain := false
		if c.cfg.WriteRoot != "" && c.cfg.WriteRoot == proj.Dir && len(i.Changes) == 1 {
			ch := i.Changes[0]
			name := filepath.Base(ch.Path)
			plain = ch.Kind.Type == "add" && approval.PlainTextFileName(name) && len(ch.Diff) <= 16000 &&
				(ch.Path == name || ch.Path == filepath.Join(c.cfg.WriteRoot, name))
		}
		if !plain && c.cfg.EditRoot != "" && c.cfg.EditRoot == proj.Dir {
			r.msg.Details, r.files = patchReview(proj.Dir, i)
			if r.msg.Details != nil {
				r.negative = "decline"
				return r
			}
		}
		if c.cfg.WriteRoot == "" || c.cfg.WriteRoot != proj.Dir || i.Type != "fileChange" || len(i.Changes) != 1 {
			return nil
		}
		change := i.Changes[0]
		label = filepath.Base(change.Path)
		file := filepath.Join(c.cfg.WriteRoot, label)
		if change.Kind.MovePath != nil || change.Kind.MovePathCamel != nil || change.Kind.Type != "add" || !approval.PlainTextFileName(label) || (change.Path != label && change.Path != file) || len(change.Diff) > 16000 || !absent(file) {
			return nil
		}
		checked, _, ok := inspectFile(proj.Dir, label, true)
		if !ok {
			return nil
		}
		r.files = []checkedFile{checked}
		op, content = "create", change.Diff
	default:
		return nil
	}
	r.msg.Details = &approval.Details{Operation: op, TargetKind: "file", Target: label, Content: content,
		Negative: negative, AllowSession: r.allowSession}
	if op == "command" {
		r.msg.Details.TargetKind = "project"
	}
	if !r.msg.Valid() {
		return nil
	}
	r.negative = negative
	return r
}

func (c *client) Decide(ctx context.Context, q approval.Decision) error {
	if !q.Valid() || q.Choice == "directory_session" {
		return errUnavailable
	}
	if q.InstanceID != c.instance {
		return agents.ErrApprovalUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	project, err := c.validate(ctx, id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	s := c.states[id]
	var selected *request
	if s != nil && s.project.sameBinding(project) && s.turnID == q.TurnID && s.status == "running" {
		for _, r := range s.pending {
			if !r.used && r.msg.Ref == q.Ref && r.msg.ActiveAt(time.Now().UnixMilli()) {
				if !r.offers(c.cfg, q.Choice) {
					c.mu.Unlock()
					return agents.ErrApprovalUnavailable
				}
				selected = r
				break
			}
		}
	}
	c.mu.Unlock()
	if selected == nil {
		return agents.ErrApprovalUnavailable
	}
	if !c.connected() {
		return errUnavailable
	}
	result, ok := selected.result(c.cfg, q.Choice)
	if !ok {
		return agents.ErrApprovalUnavailable
	}
	c.mu.Lock()
	current := c.states[id]
	// Validation can do filesystem I/O. A failed or superseded approval
	// leaves the original decline available. Consume before the write so
	// an indeterminate transport failure still cannot trigger a retry.
	active := current == s && s.status == "running" && s.turnID == q.TurnID &&
		!selected.used && selected.msg.ActiveAt(time.Now().UnixMilli()) && slices.Contains(s.pending, selected) && ctx.Err() == nil
	if active {
		selected.used = true
	}
	c.mu.Unlock()
	if !active {
		return agents.ErrApprovalUnavailable
	}
	return c.write(ctx, object{"id": selected.id, "result": result})
}

// The paginated history endpoint may omit the pending change. Resume carries
// the actual patch. A snapshot alone can never create an actionable approval.
func (c *client) finishReplay(s *state, snapshot page[turn]) func() {
	s.replaying = false
	s.replayAnswers = nil
	if s.status == "running" {
		for _, t := range snapshot.Data {
			if t.ID != s.turnID || t.Status != "inProgress" {
				continue
			}
			for _, i := range t.Items {
				if i.Type == "fileChange" && s.items[i.ID].ID == "" {
					if i.Status == "inProgress" {
						s.observeItem(i, false)
					}
					s.items[i.ID] = i
				}
			}
		}
		for _, in := range s.deferred {
			if in.event.TurnID == s.turnID {
				c.enqueueApproval(s, in.packet, in.event)
			}
		}
	}
	s.deferred = nil
	return c.reviewWork(s)
}
