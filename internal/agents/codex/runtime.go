package codex

import (
	"context"
	"slices"
	"strings"
	"time"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type state struct {
	position                   replyPosition
	telemetry                  turnTelemetry
	policy                     permissionState
	project                    project
	turnID, status, item, text string
	promptHint                 string
	promptUntil                time.Time
	replyRevision              int
	replyComplete              bool
	choices                    map[string]selection
	items                      map[string]item
	pending                    []*request
	questions                  []*pendingQuestion
	replayAnswers              map[string]bool
	walks                      map[string]historyWalk
	replaying, reviewing       bool
	pendingReview              string
	reviewCandidate            string
	checked                    time.Time
	deferred                   []approvalInput
}

func (c *client) bind(p project, id string) *state {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bindLocked(p, id)
}
func (c *client) bindLocked(p project, id string) *state {
	s := &state{walks: map[string]historyWalk{}, project: p, choices: map[string]selection{}, items: map[string]item{}}
	c.states[id] = s
	return s
}
func (s *state) syncTurn(t turn) {
	if t.ID == "" {
		return
	}
	if t.ID != s.turnID {
		s.promptHint = ""
		s.turnID = t.ID
		// A matching usage event may arrive before the initial turn page.
		usage := s.telemetry.usage
		s.telemetry = turnTelemetry{}
		if usage.turn == t.ID {
			s.telemetry.usage = usage
		}
		s.item = ""
		s.text = ""
		s.replyRevision, s.replyComplete = 0, false
		s.position = replyPosition{}
		s.questions = nil
		s.replayAnswers = nil
		s.items = map[string]item{}
		s.pending = nil
		s.deferred = nil
	}
	switch t.Status {
	case "inProgress":
		s.status = "running"
	case "completed":
		s.status = "completed"
	case "interrupted":
		s.status = "cancelled"
	case "failed":
		s.status = "failed"
	default:
		return
	}
	if s.status != "running" {
		s.questions = nil
		s.pending = nil
		s.deferred = nil
		s.items = map[string]item{}
	}
	s.observeTurn(t)
	// The cursor represents the latest visible reply, not the earlier async
	// question or intermediate messages already delivered in history.
	if s.text == "" || t.Status == "completed" {
		if i, ok := lastVisibleReply(t.Items); ok && (t.Status == "completed" || s.item == "" || s.item == i.ID) {
			s.replaceReply(i, t.Status == "completed" || i.CompletedAtMS > 0)
		}
	}
	for _, i := range t.Items {
		if s.status == "running" && i.Type == "fileChange" && (!s.replaying || s.items[i.ID].ID == "") {
			s.items[i.ID] = i
		}
	}
}

// A reconnection is only a subscription. Never infer permission or launch
// another turn from a stored interrupted/in-progress status.
func (c *client) attach(ctx context.Context, id string) (*state, error) {
	p, err := c.validate(ctx, id)
	if err != nil {
		return nil, err
	}
	s, err := c.subscribe(ctx, id, p)
	if err == nil && !c.currentCheckout(ctx, id, p) {
		return nil, errUnavailable
	}
	return s, err
}

// The caller holds the per-thread lock and has checked current membership.
func (c *client) subscribe(ctx context.Context, id string, p project) (*state, error) {
	c.mu.Lock()
	if existing := c.states[id]; existing != nil && existing.project.sameBinding(p) {
		c.mu.Unlock()
		return existing, nil
	}
	s := c.bindLocked(p, id)
	s.replaying = true
	c.mu.Unlock()
	var r threadResult
	req := object{"threadId": id, "excludeTurns": true, "initialTurnsPage": object{"limit": 1, "itemsView": "full", "sortDirection": "desc"}}
	var mark replyMark
	err := c.callMarked(ctx, "thread/resume", req, &r, func() { mark = replyMark{s.turnID, s.item, s.text} })
	if err == nil && r.Thread.ID == id && p.matches(r.Thread) {
		c.mu.Lock()
		if c.states[id] == s {
			if s.policy.changes == 0 {
				s.policy.commands = r.commandSettings
			}
			s.restoreActiveReply(r.InitialTurnsPage, mark)
		}
		c.mu.Unlock()
		// Do not overwrite a replayed approval or a concurrent turn/start event.
		latest, e := c.turns(ctx, id, 1, "")
		if e == nil {
			c.mu.Lock()
			if c.states[id] != s {
				c.mu.Unlock()
				return nil, errUnavailable
			}
			if len(latest.Data) > 0 {
				// A replayed request can seed the ID before history arrives.
				// Restore that turn without reviving a terminal or older one.
				if s.turnID == "" || s.turnID == latest.Data[0].ID && s.status == "running" {
					s.syncTurn(latest.Data[0])
				} else if s.turnID == latest.Data[0].ID {
					// A summary-only completion can race full history during attach.
					s.observeTurn(latest.Data[0])
				}
				s.restoreAsyncQuestions(c.instance, id, latest.Data[0])
			}
			work := c.finishReplay(s, r.InitialTurnsPage)
			c.mu.Unlock()
			if work != nil {
				work()
			}
			return s, nil
		}
	}
	c.mu.Lock()
	if c.states[id] == s {
		delete(c.states, id)
	}
	c.mu.Unlock()
	return nil, errUnavailable
}

func (c *client) begin(ctx context.Context, id string, s *state, input []object, choice selection, fast *bool, first *permissionKey) error {
	c.mu.Lock()
	if c.states[id] != s {
		c.mu.Unlock()
		return errUnavailable
	}
	if first != nil && (s.turnID != "" || s.replaying || len(s.pending) > 0 || len(s.questions) > 0 || s.policy.changes != 0) {
		c.mu.Unlock()
		return agents.ErrStartNotDispatched
	}
	running := s.status == "running"
	c.mu.Unlock()
	if running {
		return agents.ErrTurnBusy
	}
	params := object{"threadId": id, "input": input}
	if s.project.worktreeRoot != "" {
		if !c.currentCheckout(ctx, id, s.project) {
			return agents.ErrPromptNotSubmitted
		}
		setCheckout(params, s.project.Dir)
	}
	if choice.model != "" {
		params["model"] = choice.model
		if choice.effort != "" {
			params["effort"] = choice.effort
		}
	}
	if fast != nil {
		params["serviceTierForTurn"] = serviceTier(*fast)
	}
	if first != nil {
		// Bind the first turn to the settings just confirmed, even if a
		// different client changes defaults in the meantime.
		setStartMode(params, first.mode)
		if first.legacy {
			params["sandboxPolicy"] = legacySandbox(first.profile)
		} else {
			params["permissions"] = first.profile
		}
	}
	var result struct{ Turn turn }
	if err := c.call(ctx, "turn/start", params, &result); err != nil || result.Turn.ID == "" {
		return errUnavailable
	}
	c.mu.Lock()
	if s.turnID != result.Turn.ID {
		s.syncTurn(result.Turn)
	}
	if choice.model != "" {
		s.choices[result.Turn.ID] = choice
	}
	c.mu.Unlock()
	return nil
}
func (c *client) Steer(ctx context.Context, q message.Steer) error {
	id := nativeID(q.SessionID)
	if id == "" || !q.Valid() || len(q.Attachments) != 0 {
		return agents.ErrPromptNotSubmitted
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := c.attach(ctx, id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	ready := c.states[id] == s && s.status == "running" && !s.replaying && s.turnID == q.TurnID && len(s.pending) == 0 && s.openQuestion() == nil
	c.mu.Unlock()
	if !ready {
		return agents.ErrPromptNotSubmitted
	}
	input, err := turnInput(q.Text, q.LocalImages)
	if err != nil {
		return agents.ErrPromptNotSubmitted
	}
	if err := c.directInput(ctx, id, s.project, true); err != nil || !c.currentCheckout(ctx, id, s.project) {
		return agents.ErrPromptNotSubmitted
	}
	params := object{"threadId": id, "expectedTurnId": q.TurnID, "input": input}
	var result struct{ TurnID string }
	if err := c.call(ctx, "turn/steer", params, &result); err != nil || result.TurnID != q.TurnID {
		return errUnavailable
	}
	return nil
}

func (c *client) Send(ctx context.Context, q message.Send) error {
	if !q.Valid() || len(q.Attachments) != 0 || strings.TrimSpace(q.Text) == "" || len(q.Text) > 16384 {
		return errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	var revision string
	if q.Fast != nil {
		current, e := c.readSettings(ctx, id, true)
		if e != nil || current.model.Fast == nil || current.provider == "" ||
			!c.permitted(ctx, current.provider, q.Model, q.Effort, q.Fast, current.model.Model == q.Model) {
			return errUnavailable
		}
		revision = current.model.Revision
	} else if !c.permitted(ctx, "", q.Model, q.Effort, nil, false) {
		return errUnavailable
	}
	s, err := c.attach(ctx, id)
	if err != nil {
		return err
	}
	if q.Fast != nil {
		c.mu.Lock()
		unchanged := revision != "" && s.policy.revision == revision
		idle := s.policy.idle
		c.mu.Unlock()
		if !unchanged {
			return errUnavailable
		}
		if !idle {
			return agents.ErrTurnBusy
		}
	}
	input, err := turnInput(q.Text, q.LocalImages)
	if err != nil {
		return agents.ErrPromptNotSubmitted
	}
	if err := c.directInput(ctx, id, s.project, false); err != nil {
		return err
	}
	return c.begin(ctx, id, s, input, selection{q.Model, q.Effort}, q.Fast, nil)
}
func (c *client) Start(ctx context.Context, q session.Start) (session.Info, error) {
	var zero session.Info
	if !c.cfg.Create || !q.Valid() || len(q.Attachments) != 0 || q.Agent != "codex" || strings.TrimSpace(q.Text) == "" {
		return zero, errUnavailable
	}
	if q.Permission != "" && (!c.cfg.PermissionSwitch || q.Permission == "full-access" && !c.cfg.FullAccess) {
		return zero, agents.ErrStartNotDispatched
	}
	input, err := turnInput(q.Text, q.LocalImages)
	if err != nil {
		return zero, agents.ErrStartNotDispatched
	}
	if !c.permitted(ctx, "", q.Model, q.Effort, q.Fast, false) {
		return zero, errUnavailable
	}
	p, pin, err := c.startWorkspace(ctx, q)
	if err != nil {
		return zero, err
	}
	params := object{"cwd": p.Dir, "ephemeral": false, "historyMode": "paginated"}
	if q.Worktree != nil {
		setCheckout(params, p.Dir)
	}
	if !p.general() {
		params["projectId"] = p.Native
	}
	if q.Model != "" {
		params["model"] = q.Model
	}
	if q.Fast != nil {
		params["serviceTier"] = serviceTier(*q.Fast)
	}
	var access profileAccess
	if q.Permission != "" {
		access = c.startProfiles(ctx, p.Dir)
		if !slices.Contains(access.startChoices(), q.Permission) {
			return zero, agents.ErrStartNotDispatched
		}
		setStartMode(params, q.Permission)
	}
	var r struct {
		Thread                thread
		RuntimeWorkspaceRoots []string
		nativePermissions
	}
	if err := c.call(ctx, "thread/start", params, &r); err != nil || !p.matches(r.Thread) || r.Thread.ProjectID != p.Native {
		return zero, agents.ErrStartNotDispatched
	}
	var first *permissionKey
	if q.Permission != "" {
		first = access.verifiedStart(c.serverHome, r.Thread, q.Permission, r.nativePermissions, r.RuntimeWorkspaceRoots)
		if first == nil {
			return zero, agents.ErrStartNotDispatched
		}
	}
	if q.Fast != nil {
		// Verify the actual provider and tier before sending the first text.
		actual := nativeFast(string(r.ServiceTier))
		if r.Model != q.Model || actual == nil || *actual != *q.Fast || r.ModelProvider == "" ||
			!c.permitted(ctx, r.ModelProvider, q.Model, q.Effort, q.Fast, false) {
			return zero, errUnavailable
		}
	}
	id := r.Thread.ID
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return zero, err
	}
	defer unlock()
	if q.Worktree != nil {
		c.mu.Lock()
		existing := c.states[id] != nil
		c.mu.Unlock()
		if existing || !c.verifyCheckout(ctx, pin, *q.Worktree, r.Thread, r.Cwd, r.RuntimeWorkspaceRoots) ||
			c.rememberWorktree(id, pin) != nil {
			return zero, agents.ErrStartNotDispatched
		}
	}
	// Another device may have discovered the new thread between
	// thread/start and acquiring its lock. Keep that live subscription.
	c.mu.Lock()
	s := c.states[id]
	if s == nil {
		s = c.bindLocked(p, id)
	}
	c.mu.Unlock()
	if !s.project.sameBinding(p) {
		return zero, errUnavailable
	}
	if err := c.begin(ctx, id, s, input, selection{q.Model, q.Effort}, q.Fast, first); err != nil {
		if q.Worktree != nil && (err == agents.ErrPromptNotSubmitted || err == agents.ErrTurnBusy) {
			return zero, agents.ErrStartNotDispatched
		}
		return zero, err
	}
	// turn/start can succeed before thread/list has indexed the new ID.
	// Give the first history/read a chance to see it. The turn is already
	// accepted, so a slow index must never cause a retry of either write.
	c.waitForIndex(ctx, p, id)
	info := c.info(p, r.Thread)
	info.Created = true
	if !c.cfg.Redact {
		info.Title = session.FirstTitle(q.Text)
	}
	return info, nil
}
func (c *client) waitForIndex(ctx context.Context, p project, id string) {
	if p.worktreeRoot != "" {
		// Resolve the new pin against its original registration.
		p.Dir, p.worktreeRoot, p.detached, p.requireID = p.worktreeRoot, "", false, false
	}
	ctx, cancel := context.WithTimeout(ctx, 650*time.Millisecond)
	defer cancel()
	for delay := 20 * time.Millisecond; ; delay = min(delay*2, 160*time.Millisecond) {
		if ctx.Err() != nil {
			return
		}
		rows, err := c.threads(ctx, p, id)
		if err != nil || len(rows) != 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (c *client) Stop(ctx context.Context, q session.Stop) error {
	if !q.Valid() {
		return errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := c.attach(ctx, id)
	if err != nil {
		return err
	}
	c.mu.Lock()
	valid := s.turnID == q.TurnID && (q.All || s.status == "running")
	c.mu.Unlock()
	if !valid {
		return errUnavailable
	}
	if q.All {
		return c.stopAll(ctx, s, id, q)
	}
	return c.call(ctx, "turn/interrupt", object{"threadId": id, "turnId": q.TurnID}, nil)
}
func (c *client) Continue(ctx context.Context, q session.Continue) error {
	if !q.Valid() {
		return errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := c.attach(ctx, id)
	if err != nil {
		return err
	}
	r, err := c.turns(ctx, id, 1, "")
	if err != nil || len(r.Data) != 1 || r.Data[0].ID != q.TurnID || r.Data[0].Status != "interrupted" {
		return errUnavailable
	}
	c.mu.Lock()
	valid := s.turnID == q.TurnID && s.status == "cancelled" && len(s.pending) == 0
	c.mu.Unlock()
	if !valid {
		return errUnavailable
	}
	if err := c.directInput(ctx, id, s.project, false); err != nil {
		return err
	}
	return c.begin(ctx, id, s, []object{}, selection{}, nil, nil)
}
func (c *client) Read(ctx context.Context, q session.Read) (protocol.Payload, error) {
	id := nativeID(q.SessionID)
	if id == "" || !q.Valid() {
		return nil, errUnavailable
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return nil, err
	}
	defer unlock()
	s, err := c.readState(ctx, id)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[id] != s {
		return nil, errUnavailable
	}
	for _, p := range s.pending {
		if p.loading == nil && !p.used && p.msg.ActiveAt(time.Now().UnixMilli()) {
			if d := p.msg.Details; d != nil {
				if d.Scoped() && !q.IncludeApprovalScopes ||
					d.Operation == "network" && !q.IncludeNetwork ||
					d.Operation == "command_file_write" && !q.IncludeCommandFile ||
					d.Operation == "patch" && !q.IncludeChanges {
					continue
				}
				msg, copy := p.msg, *d
				copy.Changes = slices.Clone(d.Changes)
				copy.PersistentArgv = slices.Clone(d.PersistentArgv)
				msg.Details = &copy
				return msg, nil
			}
			return p.msg, nil
		}
	}
	if q.IncludeQuestion && s.status == "running" {
		if r := s.openQuestion(); r != nil {
			return r.card, nil
		}
	}
	tid, status := s.turnID, s.status
	if tid == "" {
		tid = "idle"
		status = "completed"
	}
	step := -1
	if s.replyRevision > 0 {
		step = s.replyRevision
	}
	reset := tid != q.TurnID || q.Step != step && (step > 0 || q.Step > 0)
	text, reset := s.position.chunk(s.text, q.Offset, reset)
	final := status != "running" && s.position.bytes == len(s.text)
	if !final {
		status = "running"
	}
	d := message.Delta{SessionID: q.SessionID, TurnID: tid, Step: step, Offset: s.position.runes, Reset: reset, Final: final, State: status, Text: text}
	if q.IncludeReplyKey && tid != "idle" {
		d.ReplyKey = replyKey(s.turnID, s.item)
	}
	if q.IncludePromptSuggestion && d.CanSuggest() && !s.replaying && !s.reviewing && s.promptHint != "" {
		if time.Now().Before(s.promptUntil) {
			d.PromptSuggestion = s.promptHint
		} else {
			s.promptHint = ""
		}
	}
	return d, nil
}

// readState shares the same short membership check across stream and telemetry
// polls. The caller holds the per-thread operation lock and checks the returned
// pointer under c.mu before copying state. File access always revalidates.
func (c *client) readState(ctx context.Context, id string) (*state, error) {
	c.mu.Lock()
	s := c.states[id]
	c.mu.Unlock()
	if s == nil {
		return c.attach(ctx, id)
	}
	if !c.currentCheckout(ctx, id, s.project) {
		return nil, errUnavailable
	}
	if time.Since(s.checked) > time.Second {
		p, err := c.validate(ctx, id)
		if err != nil || !s.project.sameBinding(p) {
			// A newer request can cancel a speculative follow check. Return
			// no data and leave checked expired. The next read must validate
			// again before it can reuse any stream or pending approval.
			if (err == context.Canceled || err == context.DeadlineExceeded) && c.connected() {
				return nil, errUnavailable
			}
			c.mu.Lock()
			if c.states[id] == s {
				delete(c.states, id)
			}
			c.mu.Unlock()
			return nil, errUnavailable
		}
		s.checked = time.Now()
	}
	return s, nil
}
