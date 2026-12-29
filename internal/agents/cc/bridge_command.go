package cc

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

// Hand off at most one command per poll. The Mod matches replies by key.
func (b *bridge) pollCommand(e *engine, v event) any {
	if job := e.job; job != nil && job.Op == "desktopModel" {
		if job.confirming {
			ok := e.selection.Model == job.Model && (job.Effort == "" || job.Effort == e.selection.Effort) && e.current.State != "running"
			job.reply <- event{OK: ok}
			e.job = nil
		} else if !job.taken && !e.canSelect(*job) {
			job.reply <- event{}
			e.job = nil
		}
	}
	if job := e.job; job != nil && job.modeCall() {
		if job.confirming {
			// Only a distinct heartbeat can read the post-call engine state.
			ok := e.mode.available && e.mode.value == job.Mode && e.mode.version > job.Version && e.current.State != "running"
			job.reply <- event{OK: ok}
			e.job = nil
		} else if !job.taken && (!b.canSwitch(e) || e.mode.ticket != job.ticket) {
			job.reply <- event{}
			e.job = nil
		}
	}
	if e.job != nil && !e.job.taken && !e.job.preparing {
		if e.job.Op == "runCommand" && !b.currentComposer(e, e.job) {
			e.job.reply <- event{}
			e.job = nil
			return struct{}{}
		}
		if e.job.Op == "task" && !b.currentSuggested(e, e.job) {
			e.job.reply <- event{}
			e.job = nil
			return struct{}{}
		}
		if e.job.Op == "manage" && !b.currentManagement(e, e.job) {
			e.job.reply <- event{}
			e.job = nil
			return struct{}{}
		}
		if e.job.Op == "continue" {
			job := e.job
			job.preparing = true
			consumed := b.consumeContinuation(e, v)
			job.preparing = false
			if job != e.job {
				// Cancellation, shutdown or a new binding won during I/O.
				return struct{}{}
			}
			if !consumed {
				// This specific request never reached the host. A concurrent
				// device may already be starting another turn.
				e.job.reply <- event{localErr: agents.ErrContinuationUnavailable}
				e.job = nil
				return struct{}{}
			}
		}
		if e.job.Op == "steer" && (!v.CanSteer || v.DesktopWait || v.NativePending || v.PendingCall != "" || !b.steerable(e, v.ID, e.job.TID)) {
			e.job.reply <- event{localErr: agents.ErrPromptNotSubmitted}
			e.job = nil
			return struct{}{}
		}
		if e.job.Op == "send" && !e.allows(e.job.Model, e.job.Effort) {
			e.job.reply <- event{}
			e.job = nil
			return struct{}{}
		}
		if job := e.job; job.Op == "create" {
			valid := b.canStart(e, *job)
			if valid && job.Worktree != nil {
				job.preparing = true
				valid = b.checkReservedBase(job)
				job.preparing = false
				if job != e.job {
					return struct{}{}
				}
				valid = valid && b.canStart(e, *job)
			}
			if !valid {
				job.reply <- event{localErr: agents.ErrStartNotDispatched}
				e.job = nil
				return struct{}{}
			}
		}
		if e.job.Op == "stopAll" && (!e.stopAll || e.current.State != "running" || e.current.TID != e.job.TID) {
			e.job.reply <- event{}
			e.job = nil
			return struct{}{}
		}
		if e.job.modeCall() {
			e.mode.ticket = ""
		}
		if e.job.Op == "desktopModel" {
			e.modelTicket = ""
		}
		if e.job.Answer != nil && !e.canAnswer(*e.job.Answer) {
			e.job.reply <- event{localErr: agents.ErrQuestionUnavailable}
			e.job = nil
			return struct{}{}
		}
		if run := b.cli.running[v.ID]; run != nil && run.interrupted != nil && (e.job.Op == "continue" || e.job.Op == "send") {
			job, held, epoch, current := e.job, run.interrupted, e.startEpoch, e.current
			if !b.isCLIBound(v.ID) {
				job.reply <- event{}
				e.job = nil
				return struct{}{}
			}
			job.preparing = true
			b.mu.Unlock()
			ok := b.removeCLIMarker(v.ID, held)
			b.mu.Lock()
			job.preparing = false
			if job != e.job {
				return struct{}{}
			}
			if !ok || b.live(v.ID) != e || b.cli.running[v.ID] != run || e.startEpoch != epoch ||
				run.interrupted != held || e.current != current || e.hasQuestion() ||
				job.Op == "send" && !e.allows(job.Model, job.Effort) {
				e.job.reply <- event{}
				e.job = nil
				return struct{}{}
			}
			run.interrupted = nil
			// A late echo of the previous cancelled state cannot authorize
			// another dispatch while the first message is being accepted.
			if e.current.TID == run.spec.Interrupted {
				e.current.State = "completed"
			}
		}
		e.job.taken = true
		out := *e.job
		if out.Op == "create" {
			b.starts.Dispatched++
		}
		if out.FirstGate {
			b.starts.FirstGate++
			if !b.cfg.Redact && out.Mode == "" && out.Worktree == nil {
				out.FirstTitle = session.FirstTitle(out.Text)
			}
			out.Text = ""
		}
		return out
	}
	// Writes have priority on the next poll. A history read already
	// dispatched to the Mod never owns the command slot.
	if r := e.history; r != nil && !r.taken {
		r.taken = true
		return r.command
	}
	if p := e.prediction; p != nil && !p.taken {
		if !b.currentComposer(e, p) {
			p.reply <- event{}
			e.prediction = nil
			return struct{}{}
		}
		p.taken = true
		return *p
	}

	return nil
}

func (b *bridge) acknowledge(e *engine, v event) any {
	if p := e.prediction; p != nil && p.taken && p.Key == v.Key {
		v.OK = v.OK && p.composer.armed && b.currentComposer(e, p)
		p.reply <- v
		e.prediction = nil
		return struct{}{}
	}
	if r := e.history; r != nil && r.taken && r.Key == v.Key {
		if v.OK && r.InputImages && r.Op == "history" {
			v.historyImages = r.images.ready
		}
		r.reply <- v
		e.releaseHistory(r)
		return struct{}{}
	}
	if e.job == nil || !e.job.taken || e.job.Key != v.Key || e.job.confirming {
		return nil
	}
	if e.job.Op == "manage" && v.OK {
		v.OK = b.finishManagement(e.job, v)
	}
	if e.job.Op == "task" && v.OK {
		v.OK = matchedTaskReceipt(e.job, v)
	}
	if e.job.Op == "runCommand" && v.OK {
		v.OK = b.commandAccepted(e, e.job, v.CommandResult)
	}
	if e.job.FirstGate && v.OK {
		if v.Created == nil || v.Created.ID == e.job.ID || !localID.MatchString(v.Created.ID) ||
			e.job.Worktree != nil && (e.job.start == nil || e.job.start.checkout == nil || e.job.start.checkout.id != v.Created.ID) ||
			v.Created.Project != e.job.Project || !b.accepts(*v.Created) || b.created[v.Created.ID] != "" {
			return nil
		}
		e.job.first = &firstStart{child: *v.Created}
		b.starts.Child++
		e.job.confirming = true
		return struct{}{}
	}
	if (e.job.modeCall() || e.job.Op == "desktopModel") && v.OK {
		e.job.confirming = true
		return struct{}{}
	}
	if answer := e.job.Answer; answer != nil && e.question != nil && e.question.req.Ref == answer.Ref {
		e.question.closed = true
	}
	e.job.reply <- v
	e.job = nil

	return struct{}{}
}

func (b *bridge) call(ctx context.Context, id string, c command) (event, error) {
	b.mu.Lock()
	if c.Op == "create" {
		if !b.reserveStart(ctx, &c) {
			b.mu.Unlock()
			return event{}, agents.ErrStartNotDispatched
		}
		id = c.ID
	}
	if c.Op == "manage" {
		if !b.reserveManagement(ctx, &c) {
			b.mu.Unlock()
			return event{}, errInactive
		}
		id = c.ID
	}
	if b.managing[id] != nil {
		b.mu.Unlock()
		if c.Op == "create" {
			return event{}, agents.ErrStartNotDispatched
		}
		return event{}, errInactive
	}
	e := b.live(id)
	if c.Op == "task" && !b.reserveSuggested(ctx, e, id, &c) {
		b.mu.Unlock()
		return event{}, errInactive
	}
	if r := b.cli.running[id]; r != nil && e != nil {
		r.used = time.Now()
		if r.first {
			b.mu.Unlock()
			return event{}, agents.ErrTurnBusy
		}
	}
	if c.Op == "steer" && (!b.steerable(e, id, c.TID) || e.job != nil) {
		b.mu.Unlock()
		return event{}, agents.ErrPromptNotSubmitted
	}
	if c.Op == "desktopModel" {
		if e == nil || !e.canSelect(c) {
			b.mu.Unlock()
			return event{}, errInactive
		}
		c.Previous, c.PreviousLevel = e.selection.Model, e.selection.Effort
	}
	if c.Op == "switchMode" {
		if !b.canSwitch(e) || c.ticket != e.mode.ticket || !slices.Contains(e.mode.choices, c.Mode) {
			b.mu.Unlock()
			return event{}, errInactive
		}
		c.Version = e.mode.version
		c.Op = "desktopMode"
		if e.mode.plan && c.Mode == "plan" {
			c.Op = "enterPlan"
		}
	}
	if c.Answer != nil && e != nil {
		if !e.canAnswer(*c.Answer) || e.job != nil && e.job.Answer != nil {
			b.mu.Unlock()
			return event{}, agents.ErrQuestionUnavailable
		}
		c.Token = e.question.token
	}
	if e != nil && c.Op == "continue" && !isCLI(id) && ctx.Err() == nil &&
		(!e.canContinue(c.TID) || e.job != nil && e.job.Op == "continue") {
		b.mu.Unlock()
		return event{}, agents.ErrContinuationUnavailable
	}
	if e != nil && c.Op == "send" && (e.current.State == "running" || e.job != nil && (e.job.Op == "send" || e.job.Op == "continue")) {
		b.mu.Unlock()
		return event{}, agents.ErrTurnBusy
	}
	if e == nil || e.job != nil || e.exiting() || ctx.Err() != nil || (c.TID != "" && e.current.TID != c.TID) ||
		(c.Op == "send" && !e.allows(c.Model, c.Effort)) ||
		(c.Op == "stopAll" && (!b.cfg.StopAll || !e.stopAll || e.current.State != "running")) ||
		(c.Op == "stop" && e.current.State != "running") || (c.Op == "continue" && !e.canContinue(c.TID)) {
		b.mu.Unlock()
		if c.Op == "create" {
			return event{}, agents.ErrStartNotDispatched
		}
		return event{}, errInactive
	}
	c.ID = id
	c.SID = e.sid
	if c.Op == "runCommand" {
		c.TID = e.current.TID
		c.composer.epoch = e.startEpoch
		if !b.currentComposer(e, &c) {
			b.mu.Unlock()
			return event{}, errInactive
		}
	}
	c.Key = uuid.NewString()
	c.reply = make(chan event, 1)
	e.job = &c
	if c.Management != nil {
		if b.managing == nil {
			b.managing = make(map[string]*command)
		}
		b.managing[c.Management.SessionID] = &c
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if c.Management != nil && b.managing[c.Management.SessionID] == &c {
			delete(b.managing, c.Management.SessionID)
		}
		if e.job == &c {
			e.job = nil
		}
		b.mu.Unlock()
	}()
	timeout := commandTimeout
	if c.Op == "runCommand" {
		timeout = composerTimeout
	}
	if c.start != nil {
		timeout = time.Until(c.start.deadline)
	}
	if c.Op == "desktopMode" || c.Op == "desktopModel" {
		timeout = 1600 * time.Millisecond
	}
	uncertain := func(err error) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if e.job == &c {
			e.job = nil
		}
		// Dispatch and withdrawal are serialized by b.mu. Once taken,
		// even a matching rejection cannot rule out a Desktop side effect.
		if c.Op == "create" && !c.taken {
			return agents.ErrStartNotDispatched
		}
		if (c.Op == "desktopMode" || c.Op == "desktopModel") && c.taken {
			return agents.ErrDesktopConfirmation
		}
		return err
	}
	select {
	case <-time.After(timeout):
		return event{}, uncertain(errInactive)
	case <-ctx.Done():
		return event{}, uncertain(ctx.Err())
	case v := <-c.reply:
		if v.localErr != nil {
			return v, v.localErr
		}
		if !v.OK {
			// Only a matching negative acknowledgment confirms rejection.
			// Losing the engine mid-call leaves delivery uncertain.
			if v.NotSubmitted && v.Key != "" && v.Key == c.Key && (c.Op == "send" || c.Op == "continue" || c.Op == "steer") {
				return v, agents.ErrPromptNotSubmitted
			}
			if c.Answer != nil && v.Key == c.Key {
				return v, agents.ErrQuestionUnavailable
			}
			if v.Key == "" {
				return v, uncertain(errInactive)
			}
			return v, errInactive
		}
		if c.Op == "create" {
			v.ID = id // original parent, even when the receipt came from its child
		}
		return v, nil
	}
}
