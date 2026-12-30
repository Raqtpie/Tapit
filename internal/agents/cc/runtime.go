package cc

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func (b *bridge) Close() error { return nil } // The daemon owns the shared listener.
func (b *bridge) Capabilities() []string {
	caps := []string{"session.list", "session.history", "session.process", "session.read", "session.stop", "session.continue", "message.send", "message.model", "message.effort", "permission.read", "question.answer", "model.read"}
	caps = append(caps, "session.step", "session.steer-position", "session.context", "session.changes", "session.delete-pending")
	if checkDesktopHost() == nil {
		caps = append(caps, "session.task")
	}
	var panel, commands, promptSuggestions, trees bool
	var modelWrite, startOptions, stopAll, steer, startMode, archive, remove, rename bool
	b.mu.Lock()
	panel = len(b.nested) > 0
	for id, e := range b.engines {
		if b.live(id) == nil {
			continue
		}
		panel = panel || e.canPanel
		commands = commands || e.canCommands
		promptSuggestions = promptSuggestions || e.canPromptSuggestion
		trees = trees || e.selection.FirstGate && e.selection.Worktree
		modelWrite = modelWrite || e.writableModel()
		startMode = startMode || e.job == nil && b.offersStartMode(e, "", "")
		if !archive || !remove || !rename {
			for target, offer := range e.management {
				if b.canManage(id, e, target, offer.Project, nil) {
					archive = archive || offer.Archive
					remove = remove || offer.Delete
					rename = rename || offer.Rename
				}
				if archive && remove && rename {
					break
				}
			}
		}
		startOptions = startOptions || len(e.startModels) > 0
		stopAll = stopAll || e.stopAll
		steer = steer || e.canSteer
	}
	b.mu.Unlock()
	if panel {
		caps = append(caps, "session.panel")
	}
	if commands {
		caps = append(caps, "session.commands")
	}
	if promptSuggestions {
		caps = append(caps, "session.prompt-suggestion")
	}
	if trees && b.cfg.Create && discoveryEnabled(b.cfg) {
		caps = append(caps, "session.worktree")
	}
	if startMode {
		caps = append(caps, "permission.start")
	}
	if archive {
		caps = append(caps, "session.archive")
	}
	if rename {
		caps = append(caps, "session.rename")
	}
	if remove {
		caps = append(caps, "session.delete")
	}
	if steer {
		caps = append(caps, "message.steer")
	}
	if modelWrite {
		caps = append(caps, "model.set", "model.single-field")
	}
	if b.cfg.CLIPath != "" || discoveryEnabled(b.cfg) {
		caps = append(caps, "session.origins")
	}
	if b.cfg.Create || b.cfg.CLIPath != "" {
		caps = append(caps, "session.start")
		if b.cfg.Create && b.cfg.UserPlugin {
			caps = append(caps, "session.prepare-start")
			startOptions = true
		}
		if startOptions || b.cfg.CLIPath != "" {
			caps = append(caps, "message.start-options")
		}
	}
	if b.cfg.PermissionSwitch || b.cfg.DesktopModes {
		caps = append(caps, "permission.set")
	}
	if b.desktopWaitEnabled() {
		caps = append(caps, "approval.desktop-prompt")
	}
	if b.planExitEnabled() {
		caps = append(caps, "permission.plan-exit")
	}
	if b.cfg.StopAll && stopAll {
		caps = append(caps, "session.stop.all")
	}
	if b.cfg.WriteRoot != "" || b.cfg.CommandRoot != "" || b.cfg.EditRoot != "" || b.cfg.hasApprovalScopes() {
		caps = append(caps, "approval.decision")
		if b.nativeReviewsEnabled() && b.cfg.hasApprovalScopes() {
			caps = append(caps, "approval.scopes")
			if b.cfg.dynamicDirectory("Read") {
				caps = append(caps, "approval.read-parents")
			}
			if b.cfg.dynamicDirectory("Write") {
				caps = append(caps, "approval.write-parents")
			}
		}
	}
	return caps
}

func (b *bridge) List(ctx context.Context, q session.List) (session.Snapshot, error) {
	out := session.Snapshot{Agent: "cc", Models: []session.Model{}, Sessions: []session.Info{}}
	if q.Agent != "cc" || !q.Valid() {
		return out, errInactive
	}
	if q.Offset == 0 && !strings.HasPrefix(q.Project, cliProjectPrefix) {
		b.awaitIndex(ctx)
	}
	if q.PrepareStart {
		if !b.cfg.Create || !b.cfg.UserPlugin || strings.HasPrefix(q.Project, cliProjectPrefix) || ctx.Err() != nil {
			return out, errInactive
		}
		if _, ok := b.creationTarget(q.Project); !ok {
			return out, errInactive
		}
		b.prepareStart(ctx, q.Project)
	}
	cliProjects := b.cliTargets(ctx, q)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneDeletes()
	var occupied map[string]bool
	for _, p := range b.discovered.projects(b.cfg) {
		if q.Project == "" || q.Project == p.ID {
			if b.desktopScratch(p) {
				// The discovery cache outlives closed or deleted chats. Check the
				// entire catalog, not just the page about to be returned.
				if occupied == nil {
					occupied = make(map[string]bool)
					for _, id := range b.order {
						if !isCLI(id) {
							occupied[b.index[id].Project] = true
						}
					}
				}
				if occupied[p.ID] {
					item := session.Project{ID: p.ID, Name: "普通对话"}
					if q.IncludeOrigins {
						item.Origin = "scratch"
					}
					out.Projects = append(out.Projects, item)
				}
				continue
			}
			name := filepath.Base(p.Path)
			if p.ID == session.GeneralProject {
				name = "普通对话"
			}
			project := session.Project{ID: p.ID, Name: name, CanCreate: b.cfg.Create && b.creationHost(p.ID) != ""}
			if !project.CanCreate && q.IncludeStartRecovery && b.cfg.Create && b.cfg.UserPlugin {
				project.CanPrepare = b.canPrepareStart(p.ID)
			}
			if project.CanCreate && q.Offset == 0 {
				project.StartPermissions = b.startModes(p.ID)
			}
			if project.CanCreate && q.IncludeStartModels && q.Offset == 0 {
				project.StartModels = b.startOffer(p.ID)
			}
			out.Projects = append(out.Projects, project)
		}
	}
	out.Projects = append(out.Projects, cliProjects...)
	if len(out.Projects) == 0 && !(q.Project == "" && discoveryEnabled(b.cfg)) {
		return out, errInactive
	}
	out.Models = b.commonModels(q.Project)
	for _, id := range b.order {
		v := b.index[id]
		if b.cfg.DiscoverProjects {
			if _, ok := b.project(v.Project); !ok {
				continue
			}
		}
		if isCLI(id) && (!q.IncludeOrigins || !v.Created) {
			continue
		}
		if q.Project != "" && q.Project != v.Project {
			continue
		}
		if b.groupedChat(id) {
			continue
		}
		if q.Offset > 0 {
			q.Offset--
			continue
		}
		if len(out.Sessions) >= 50 {
			out.More = true
			break
		}
		// Do not launch Desktop, load a transcript or trust cached index
		// status when the engine is no longer sending heartbeats.
		v.Activity = ""
		v.CanArchive, v.CanDelete, v.CanRename = b.managementChoices(id, v.Project)
		if j := b.pendingDeletes[id].job; j != nil && j.Management.Project == v.Project {
			v.CanArchive, v.CanDelete, v.CanRename = false, false, false
			if q.IncludeDeletePending {
				v.DeletePending = &session.DeletePending{}
				if source, ok := b.index[j.ID]; ok && source.Project == j.management.parent.project &&
					(q.Project == "" || q.Project == source.Project) && !b.groupedChat(j.ID) {
					if _, allowed := b.project(source.Project); allowed {
						v.DeletePending.Source = j.ID
					}
				}
			}
		}
		if q.IncludeActivity {
			v.Activity = engineActivity(b.live(id))
		}
		out.Sessions = append(out.Sessions, v)
	}
	// A desktop menu may be repeated across hundreds of projects. The
	// phone always requests the chosen project's live menu on draft open.
	// Keep all rows and capabilities when eager menus cannot fit a frame.
	if q.Project == "" && q.IncludeStartModels && len(out.Projects) > 1 {
		fitStartMenus(&out)
	}
	return out, nil
}

func fitStartMenus(out *session.Snapshot) {
	const envelopeSpace = 4096 // request ID, activity summary and protocol framing
	if raw, err := json.Marshal(out); err == nil && len(raw) > protocol.MaxBytes-envelopeSpace {
		for i := range out.Projects {
			out.Projects[i].StartModels = nil
		}
	}
}

func engineActivity(e *engine) session.Activity {
	if e == nil {
		return session.Unknown
	}
	if e.ask != nil && e.ask.open() && e.ask.req.TurnID == e.current.TID {
		return session.Pending
	}
	if e.hasQuestion() {
		return session.Pending
	}
	switch e.current.State {
	case "running":
		return session.Running
	case "completed":
		return session.Idle
	case "cancelled":
		return session.Cancelled
	case "failed":
		return session.Failed
	}
	return session.Unknown
}

func (b *bridge) host() string { return b.creationHost("") }
func (b *bridge) creationHost(project string) string {
	return b.startParent(session.Start{Project: project})
}

// Only an ID from the project-filtered Desktop index or the configured entry
// may be opened. The URL scheme and application are never supplied by the peer.
func (b *bridge) wake(ctx context.Context, id string, requested bool) bool {
	if isCLI(id) {
		return b.wakeCLI(ctx, id, requested)
	}
	return b.wakeDesktop(ctx, id, requested, openDesktopURL)
}

func (b *bridge) wakeDesktop(ctx context.Context, id string, requested bool, open func(context.Context, string) error) bool {
	b.mu.Lock()
	if b.live(id) != nil {
		b.mu.Unlock()
		return true
	}
	v, ok := b.index[id]
	if !requested || ctx.Err() != nil || !ok || !localID.MatchString(id) || !b.hintAllowed(id, v.Project) || b.stopped || time.Since(b.opening[id]) < cacheGrace {
		b.mu.Unlock()
		return false
	}
	if b.discovered.checkouts[id].awaiting {
		if _, known := b.project(v.Project); !known {
			b.mu.Unlock()
			return false
		}
	}
	b.pruneOpenings()
	if len(b.opening) >= maxDesktopIndex {
		b.mu.Unlock()
		return false
	}
	b.opening[id] = time.Now()
	b.mu.Unlock()
	_ = open(ctx, desktopSessionPrefix+v.ID)
	return false
}
func (b *bridge) Steer(ctx context.Context, q message.Steer) error {
	if !q.Valid() || len(q.Attachments) != 0 || len(q.LocalImages) != 0 || !localID.MatchString(q.SessionID) || strings.HasPrefix(strings.TrimSpace(q.Text), "/") {
		return agents.ErrPromptNotSubmitted
	}
	_, err := b.call(ctx, q.SessionID, command{Op: "steer", TID: q.TurnID, Text: q.Text})
	return err
}

// Called at admission and on the final poll before handing the request to
// the specific Mod. A new turn, question or approval invalidates this action.
func (b *bridge) steerable(e *engine, id, tid string) bool {
	return e != nil && e.canSteer && e.current.State == "running" && e.current.TID == tid &&
		!e.exiting() && !e.hasQuestion() && !e.preparingReview &&
		(e.ask == nil || !e.ask.open()) && !b.desktopWaiting(e, id)
}

func (b *bridge) Send(ctx context.Context, q message.Send) error {
	if !q.Valid() || len(q.Text) > 16384 || strings.TrimSpace(q.Text) == "" || isCLI(q.SessionID) && !b.wakeCLI(ctx, q.SessionID, true) {
		return errInactive
	}
	_, err := b.call(ctx, q.SessionID, command{Op: "send", Text: q.Text, Model: q.Model, Effort: q.Effort, Suggestion: q.Suggestion})
	return err
}
func (b *bridge) Start(ctx context.Context, q session.Start) (_ session.Info, resultErr error) {
	if q.Agent != "cc" || !q.Valid() || q.Model == "" && q.Effort != "" || strings.TrimSpace(q.Text) == "" {
		return session.Info{}, errInactive
	}
	if strings.HasPrefix(q.Project, cliProjectPrefix) {
		if q.Permission != "" || q.Worktree != nil {
			return session.Info{}, agents.ErrStartNotDispatched
		}
		return b.startCLI(ctx, q)
	}
	defer func() { b.recordStart(resultErr) }()
	target, ok := b.creationTarget(q.Project)
	if !b.cfg.Create || !ok || target.checkDir(filepath.Dir(filepath.Dir(b.cfg.Socket))) != nil {
		return session.Info{}, agents.ErrStartNotDispatched
	}
	if q.Worktree != nil {
		w := *q.Worktree
		if !b.checkWorktreeStart(ctx, target, w) {
			return session.Info{}, agents.ErrStartNotDispatched
		}
		q.Worktree = &w
	}
	// Selection and reservation share the same bridge lock in call().
	v, err := b.call(ctx, "", command{Op: "create", Text: q.Text, Project: q.Project, Model: q.Model, Effort: q.Effort, Mode: q.Permission, Worktree: q.Worktree})
	if err != nil {
		return session.Info{}, err
	}
	if v.Created == nil || v.Created.Project != q.Project || !localID.MatchString(v.Created.ID) || v.Created.ID == v.ID {
		return session.Info{}, errInactive
	}
	if q.Model != "" && (!matchesFirstModel(q.Model, v.Created.Model) || q.Effort != "" && v.Created.Effort != q.Effort) {
		return session.Info{}, errInactive
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.accepts(*v.Created) || b.created[v.Created.ID] != "" {
		return session.Info{}, errInactive
	}
	info := *v.Created
	if !b.cfg.Redact {
		// Desktop can return a placeholder before its first title refresh.
		info.Title = session.FirstTitle(q.Text)
	}
	b.created[info.ID] = q.Project
	b.insert(info)
	return b.index[info.ID], nil
}
func (b *bridge) Stop(ctx context.Context, q session.Stop) error {
	if !q.Valid() {
		return errInactive
	}
	op := "stop"
	if q.All {
		if !b.cfg.StopAll {
			return errInactive
		}
		op = "stopAll"
	}
	_, err := b.call(ctx, q.SessionID, command{Op: op, TID: q.TurnID})
	return err
}
func (b *bridge) Continue(ctx context.Context, q session.Continue) error {
	if !q.Valid() {
		return errInactive
	}
	_, err := b.call(ctx, q.SessionID, command{Op: "continue", TID: q.TurnID, Text: "Continue the interrupted task in this conversation. Request fresh approval for any operation that needs one."})
	return err
}
func (b *bridge) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(q.SessionID)
	if !q.Valid() || e == nil {
		return nil, errInactive
	}
	if r := b.cli.running[q.SessionID]; r != nil {
		r.used = time.Now()
	}
	if a := e.ask; a != nil && a.open() {
		request := a.req
		if !request.Valid() {
			return nil, errInactive
		}
		d := *request.Details
		d.Changes = slices.Clone(d.Changes)
		d.PersistentArgv = slices.Clone(d.PersistentArgv)
		request.Details = &d
		return request, nil
	}
	if q.IncludeQuestion && e.hasQuestion() {
		return e.question.req, nil
	}
	t := e.current
	if t.TID == "" {
		t = turn{TID: "idle", State: "completed", Step: -1}
	}
	// Offsets are Unicode code points, as in the AGY adapter. Bound the raw
	// text so even JSON escaping cannot overrun the Android frame budget.
	chars := e.text
	step := t.Step
	if e.revision != 0 {
		step = e.revision
	}
	from := q.Offset
	reset := q.TurnID != t.TID || from > len(chars) || e.revision != 0 && q.Step != step
	if reset {
		from = 0
	}
	to := min(from+8192, len(chars))
	final := t.State != "running" && (!t.Snapshot || e.finalized) && to == len(chars)
	state := t.State
	if !final {
		state = "running"
	}
	delta := message.Delta{
		SessionID: q.SessionID, TurnID: t.TID, Step: step, Offset: to, Text: string(chars[from:to]),
		State: state, Final: final, Reset: reset,
		DesktopApprovalPending: q.IncludeDesktopApproval && !final && b.desktopWaiting(e, q.SessionID),
		ApprovalExpired:        final && state == "completed" && t.ApprovalExpired,
		ContinuationBlocked:    final && state == "cancelled" && t.ContinuationBlocked,
	}
	if q.IncludePromptSuggestion && delta.CanSuggest() {
		delta.PromptSuggestion = b.visiblePromptSuggestion(e, q)
		if delta.PromptSuggestion != "" && e.promptSignals.accepted {
			e.promptSignals.read = true
		}
	}
	return delta, nil
}
