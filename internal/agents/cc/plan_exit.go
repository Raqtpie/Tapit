package cc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/permission"
)

// ExitPlanMode is a native user decision, not a request for some other mode.
// No exit intent, reader ticket or native approval survives a bridge restart.
// All plan exit state is protected by bridge.mu.
const (
	// This covers only the Mod/Hook handoff, never time spent deciding.
	planHandshake    = 12 * time.Second
	planExitLifetime = 2 * time.Hour
)

type planPeerKey struct{}

type planReceipt struct {
	pid    int
	prompt string
}

type planExitOffer struct {
	pid     int
	version uint64
	tickets map[string]string // one distinct revision per authenticated device
	readers []string
}

// Tickets are renewable, device-bound UI offers, never decisions. Evict
// the oldest one at capacity. A subsequent read issues a fresh revision.
const maxPlanReaders = 256

func (o *planExitOffer) ticket(reader string) string {
	if current := o.tickets[reader]; current != "" {
		return current
	}
	if len(o.readers) >= maxPlanReaders {
		delete(o.tickets, o.readers[0])
		o.readers = o.readers[1:]
	}
	o.tickets[reader] = uuid.NewString()
	o.readers = append(o.readers, reader)
	return o.tickets[reader]
}

type planExit struct {
	id, sid, project, path, identity string
	reader, revision, stage          string
	key                              string
	version                          uint64
	handshake                        time.Time
	dispatched, armed                bool
	pid                              int
	prompt, call                     string
	flushing, flushed                bool
	donePending, doneOK              bool
	hook                             context.Context
	checks                           int
	decision                         string
	ready                            chan struct{}
}

func (b *bridge) planExitEnabled() bool { return b.cfg.UserPlugin && b.cfg.DesktopModes }

func (x *planExit) stageAs(stage string) {
	x.stage, x.revision = stage, uuid.NewString()
}

func (x *planExit) signal() {
	select {
	case <-x.ready:
	default:
		close(x.ready)
	}
}

// Return the original PermissionRequest to the desktop on any uncertainty.
// Never convert a lost phone or an unobserved plan into a native denial.
func (x *planExit) desktop() {
	if x.stage != "desktop" {
		x.stageAs("desktop")
	}
	x.decision = ""
	x.hook = nil
	x.signal()
}

func (e *engine) clearPlanExit() {
	e.exitOffer = nil
	if e.exit != nil {
		e.exit.desktop()
		e.exit = nil
	}
}

func (e *engine) exiting() bool {
	return e.exit != nil && e.exit.stage != "desktop"
}

func (e *engine) planIdle() bool {
	return e.mode.available && e.mode.value == "plan" && time.Since(e.seen) <= modeTTL &&
		e.current.State != "running" && !e.hasQuestion() && (e.ask == nil || !e.ask.open()) &&
		e.job == nil
}

func (b *bridge) exitCurrent(e *engine, x *planExit) bool {
	if x == nil || e == nil || e.exit != x || !e.exiting() || b.live(x.id) != e ||
		e.sid != x.sid || e.project != x.project || !e.planIdle() || e.mode.version != x.version || b.planEngine(x.sid) != e ||
		x.hook == nil && time.Since(x.handshake) >= planHandshake || x.hook != nil && x.hook.Err() != nil {
		return false
	}
	p, ok := b.project(e.project)
	return ok && p.Path == x.path && hintIdentity(p) == x.identity
}

func (b *bridge) describePlanExit(e *engine, reader string, s *permission.Snapshot) {
	s.PlanExit = "desktop"
	if x := e.exit; x != nil {
		if !b.exitCurrent(e, x) {
			x.desktop()
		} else if x.reader == reader {
			s.PlanExit, s.Revision = x.stage, x.revision
		}
		return
	}
	o := e.exitOffer
	if o == nil || o.version != e.mode.version || !e.planIdle() || e.job != nil || b.planEngine(e.sid) != e {
		return
	}
	s.PlanExit, s.Revision = "request", o.ticket(reader)
}

func (b *bridge) setPlanExit(ctx context.Context, v permission.Set) (permission.Snapshot, error) {
	if !b.planExitEnabled() || ctx.Err() != nil || !b.planEnabled() {
		return permission.Snapshot{}, errInactive
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(v.SessionID)
	if !b.planExitEnabled() || !v.IncludePlanExit || v.Reader == "" || !localID.MatchString(v.SessionID) ||
		e == nil || !e.planIdle() || !planHookUUID(e.sid) || b.planEngine(e.sid) != e || ctx.Err() != nil {
		return permission.Snapshot{}, errInactive
	}
	switch v.PlanExit {
	case "request":
		o := e.exitOffer
		if e.exit != nil || e.job != nil || o == nil || o.version != e.mode.version || v.Revision == "" || o.tickets[v.Reader] != v.Revision {
			return permission.Snapshot{}, errInactive
		}
		p, ok := b.project(e.project)
		identity := hintIdentity(p)
		if !ok || identity == "" {
			return permission.Snapshot{}, errInactive
		}
		e.exitOffer = nil
		e.exit = &planExit{
			id: v.SessionID, sid: e.sid, project: e.project, path: p.Path, identity: identity, pid: o.pid,
			reader: v.Reader, key: uuid.NewString(), version: e.mode.version, handshake: time.Now(), ready: make(chan struct{}),
		}
		e.exit.stageAs("waiting")
	case "confirm", "cancel":
		x := e.exit
		if !b.exitCurrent(e, x) || x.stage != "confirm" || x.reader != v.Reader || x.revision != v.Revision ||
			x.hook == nil || x.checks < 2 {
			return permission.Snapshot{}, errInactive
		}
		x.stageAs("waiting")
		if v.PlanExit == "cancel" {
			x.decision = "deny"
			x.signal()
		} else {
			// The next matching Mod poll must independently recheck noPlan.
			x.decision = "exit"
		}
	default:
		return permission.Snapshot{}, errInactive
	}
	return permission.Snapshot{SessionID: v.SessionID, Mode: "plan", Choices: []string{},
		PlanExit: e.exit.stage, Revision: e.exit.revision}, nil
}

// Polling must remain live while $.tool.call is awaiting the native hook.
// Dispatch exactly once, independently of history reads and normal jobs.
func (b *bridge) pollPlanExit(e *engine, v event) any {
	if !b.planExitEnabled() || !localID.MatchString(v.ID) || !planHookUUID(v.SID) ||
		!e.planIdle() || v.Mode == nil || v.PendingCall != "" || v.Turn != nil && v.Turn.State == "running" {
		e.clearPlanExit()
		return nil
	}
	if e.exit != nil && e.mode.version != e.exit.version {
		e.clearPlanExit()
	}
	canStart := v.Mode.CanExit && v.Mode.ExitKey == "" && v.peerPID > 1
	x := e.exit
	if x == nil {
		if !canStart {
			e.exitOffer = nil
		} else if e.exitOffer == nil || e.exitOffer.version != e.mode.version || e.exitOffer.pid != v.peerPID {
			e.exitOffer = &planExitOffer{pid: v.peerPID, version: e.mode.version, tickets: make(map[string]string)}
		}
		return nil
	}
	if x.stage == "desktop" {
		return nil
	}
	if v.peerPID != x.pid || !b.exitCurrent(e, x) {
		x.desktop()
		return nil
	}
	if !x.dispatched {
		if !canStart {
			e.clearPlanExit()
			return nil
		}
		x.dispatched, x.handshake = true, time.Now()
		return command{Op: "exitPlan", ID: x.id, SID: x.sid, Key: x.key, Version: x.version}
	}
	if !x.armed {
		if v.Mode.ExitKey != "" && v.Mode.ExitKey != x.key {
			x.desktop()
		}
		return nil
	}
	if v.Mode.ExitKey != x.key || !v.Mode.NoPlan {
		x.desktop()
		return nil
	}
	if x.hook != nil {
		if x.decision == "exit" {
			x.signal()
		} else if x.checks < 2 {
			x.checks++
			if x.checks == 2 {
				x.stageAs("confirm")
			}
		}
	}
	return nil
}

func (b *bridge) planEvent(op string, v event, e *engine) any {
	x := e.exit
	if !b.planExitEnabled() || x == nil || !x.dispatched || x.id != v.ID || x.key != v.Key || x.pid != v.peerPID {
		return nil
	}
	if op == "/plan/done" {
		if x.donePending {
			return nil
		}
		if x.flushing {
			// The client can see a complete response before Flush returns.
			// Remember one acknowledgement without blocking other engines.
			x.donePending, x.doneOK = true, v.OK
		} else {
			e.finishPlanExit(x, v.OK)
		}
		return struct{}{}
	}
	b.mu.Unlock()
	enabled := b.planEnabled()
	b.mu.Lock()
	if !enabled || x.armed || !x.dispatched || !b.exitCurrent(e, x) {
		return nil
	}
	x.armed, x.handshake = true, time.Now()
	return map[string]bool{"armed": true}
}

func (e *engine) finishPlanExit(x *planExit, ok bool) {
	// A duplicate /done must not make an already completed call retryable.
	x.dispatched, x.armed = false, false
	if x.flushed {
		e.planReceipt = planReceipt{pid: x.pid, prompt: x.prompt}
	}
	x.desktop()
	// Wait for the next authoritative mode report after a positive return.
	if !ok {
		e.clearPlanExit()
	}
}

func (b *bridge) planEnabled() bool {
	return withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		return nil
	}) == nil
}

func (b *bridge) servePlanHook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	sent := false
	defer func() {
		if !sent {
			_ = json.NewEncoder(w).Encode(struct{}{})
		}
	}()
	if !b.planExitEnabled() {
		return
	}
	f := planHookFields(r.Body, planHookInLimit, "sid", "path", "phase", "prompt", "call", "ppid", "nonce")
	n := planHookNote{
		SID: planHookString(f["sid"]), Path: discoveryPath(planHookString(f["path"])), Phase: planHookString(f["phase"]),
		Prompt: planHookString(f["prompt"]), Call: planHookString(f["call"]), Nonce: planHookString(f["nonce"]),
	}
	if !planHookUUID(n.SID) || f["prompt"] != nil && !planHookUUID(n.Prompt) || n.Path == "" ||
		json.Unmarshal(f["ppid"], &n.Parent) != nil || n.Parent <= 1 ||
		!(n.Phase == "pre" && planHookCall.MatchString(n.Call) || n.Phase == "request" && f["call"] == nil) {
		return
	}
	if n.Phase == "request" && n.Prompt == "" {
		if !planHookUUID(n.Nonce) {
			return
		}
	} else if f["nonce"] != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), planExitLifetime)
	defer cancel()
	if n.Phase == "request" {
		err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(planExitLifetime + time.Second))
		if err != nil && !errors.Is(err, http.ErrNotSupported) {
			return
		}
	}
	if !b.planEnabled() {
		return
	}
	b.mu.Lock()
	x := b.beginPlanHook(ctx, n)
	b.mu.Unlock()
	if x == nil {
		return
	}
	sent = b.waitPlanHook(ctx, x, w, n)
}

// An engine session ID must refer to one live local Desktop binding only.
func (b *bridge) planEngine(sid string) *engine {
	var target *engine
	for id, e := range b.engines {
		if e.sid != sid || b.live(id) != e {
			continue
		}
		if target != nil || !localID.MatchString(id) {
			return nil
		}
		target = e
	}
	return target
}

// PermissionRequest lacks tool_use_id. Correlate it only with one preceding
// plugin PreToolUse, for the same session, workspace, prompt and armed intent.
func (b *bridge) beginPlanHook(ctx context.Context, n planHookNote) *planExit {
	target := b.planEngine(n.SID)
	if target == nil || target.exit == nil {
		return nil
	}
	x := target.exit
	peer, _ := ctx.Value(planPeerKey{}).(int)
	if !x.armed || peer <= 1 || peer == x.pid || x.pid != n.Parent || x.path != n.Path || !b.exitCurrent(target, x) || ctx.Err() != nil {
		x.desktop()
		return nil
	}
	if n.Phase == "pre" {
		_, oldCall := b.planSeen[n.Call]
		_, oldPrompt := b.planSeen[n.Prompt]
		// A refusal can leave the Desktop on the same prompt. Only a
		// completed, acknowledged decision lets that prompt be reused.
		canReuse := target.planReceipt == (planReceipt{pid: x.pid, prompt: n.Prompt})
		if x.call != "" || oldCall || oldPrompt && !canReuse {
			x.desktop()
			return nil
		}
		if b.planSeen == nil {
			b.planSeen = make(map[string]struct{})
		}
		target.planReceipt = planReceipt{}
		b.planSeen[n.Call] = struct{}{}
		if n.Prompt != "" {
			b.planSeen[n.Prompt] = struct{}{}
		}
		x.prompt, x.call = n.Prompt, n.Call
		return nil // PreToolUse must never be held or supply an approval.
	}
	_, replay := b.planSeen[n.Nonce]
	if x.call == "" || x.prompt != n.Prompt || x.hook != nil || replay {
		x.desktop()
		return nil
	}
	if n.Nonce != "" {
		b.planSeen[n.Nonce] = struct{}{}
	}
	x.hook = ctx
	return x
}

// Never hold bridge.mu while the user is deciding. A missing heartbeat, a
// desktop answer, a replaced engine or disconnect forfeits the pending hook.
func (b *bridge) waitPlanHook(ctx context.Context, x *planExit, w http.ResponseWriter, n planHookNote) bool {
	tick := time.NewTicker(modeTTL / 4)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
		case <-x.ready:
		case <-tick.C:
		}
		enabled := ctx.Err() == nil && b.planEnabled()
		b.mu.Lock()
		if !enabled || !b.exitCurrent(b.engines[x.id], x) || ctx.Err() != nil {
			x.desktop()
			b.mu.Unlock()
			return false
		}
		select {
		case <-x.ready:
			reply := map[string]string{"sid": n.SID, "decision": x.decision}
			if n.Prompt != "" {
				reply["prompt"] = n.Prompt
			} else {
				reply["nonce"] = n.Nonce
			}
			x.flushing = true
			b.mu.Unlock()
			controller := http.NewResponseController(w)
			_ = controller.SetWriteDeadline(time.Now().Add(time.Second))
			flushed := json.NewEncoder(w).Encode(reply) == nil && controller.Flush() == nil
			b.mu.Lock()
			x.flushing, x.flushed = false, flushed
			if e := b.engines[x.id]; x.donePending && e != nil && e.exit == x && e.sid == x.sid {
				e.finishPlanExit(x, x.doneOK)
			}
			x.desktop()
			b.mu.Unlock()
			return true
		default:
			b.mu.Unlock()
		}
	}
}
