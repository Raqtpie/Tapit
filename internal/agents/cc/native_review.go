package cc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"os"
	"time"

	"tapit/protocol/session"
)

// A native prompt belongs to the Desktop engine. The Mod identifies a
// single live call. A separate PermissionRequest command owns its reply.
// These records never contain an approval decision or a persisted payload.
type nativeReviewState struct {
	pid                   int
	tid, pending          string
	pre, stage            nativeCandidate
	seen                  map[[32]byte]bool
	ended                 map[nativeEnd]bool
	blocked, awaitingIdle bool
}

// A terminal event can beat the original callback to a restarted bridge.
// Keep only negative evidence for this turn. A Mod close carries the turn
// and call directly. External hooks also need the exact prompt and input.
type nativeEnd struct {
	call, prompt string
	input        [32]byte
	fromMod      bool
}

type nativeCandidate struct {
	call, prompt string
	input        [32]byte
	at           time.Time
}

func (b *bridge) nativeReviewsEnabled() bool {
	return checkDesktopHost() == nil && b.cfg.UserPlugin && b.cfg.Launch == nil &&
		(b.cfg.CommandRoot != "" || b.cfg.WriteRoot != "" || b.cfg.EditRoot != "" || b.cfg.hasApprovalScopes())
}

func (e *engine) resetNativeCall() {
	if e.ask != nil && e.ask.nativeBinding != "" {
		e.reject()
	}
	e.native.pre = nativeCandidate{}
	e.native.stage = nativeCandidate{}
	e.native.pending = ""
}

// Called under bridge.mu after the Mod's mode and turn have been observed.
// A changed engine process cannot inherit a card by reusing a conversation ID.
func (b *bridge) observeNativeReview(e *engine, v event) {
	r := &e.native
	replaced := r.pid > 1 && r.pid != v.peerPID
	if replaced {
		e.resetNativeCall()
		e.clearPlanExit()
		e.question = nil
		e.mode = observedMode{}
		e.mode.observe(v.Mode, b.cfg)
	}
	oldTurn := (replaced || r.awaitingIdle) && e.current.State == "running" && v.Turn == nil
	if v.NativeIdle && !v.NativePending && v.PendingCall == "" && v.peerPID > 1 && oldTurn {
		// A new, demonstrably idle engine has only history. Do not invent a
		// cancellation or an expiry for the unreported end of an old turn.
		e.reject()
		e.question = nil
		e.current = turn{}
		e.replyText = replyText{}
	}
	if r.tid != e.current.TID || replaced || e.current.State != "running" {
		e.resetNativeCall()
		*r = nativeReviewState{tid: e.current.TID}
	}
	r.pid = v.peerPID
	r.awaitingIdle = oldTurn && e.current.State == "running"
	live := v.peerPID > 1 && v.NativePending && nativeCallID.MatchString(v.PendingCall) &&
		v.Turn != nil && v.Turn.TID == e.current.TID && v.Turn.State == "running" && e.current.State == "running" &&
		e.mode.available && e.mode.value == "default" && !e.hasQuestion()
	if !live {
		if r.pending != "" {
			e.resetNativeCall()
		}
		return
	}
	if r.pending != "" && r.pending != v.PendingCall {
		e.resetNativeCall()
	}
	r.pending = v.PendingCall
}

func nativeInput(tool, path, old, content string, outside bool) [32]byte {
	if tool != "WebFetch" {
		path = discoveryPath(path)
	}
	raw, _ := json.Marshal([]any{tool, path, old, content, outside})
	return sha256.Sum256(raw)
}

// This lookup is only for retiring a call. Unlike live(), it accepts an
// expired heartbeat but never updates seen, admits a card or renews a lease.
func (b *bridge) nativeEndEngine(n nativeHookNote) *engine {
	var target *engine
	for id, e := range b.engines {
		if e.sid != n.SID || e.native.pid != n.Parent {
			continue
		}
		p, ok := b.project(e.project)
		if target != nil || !localID.MatchString(id) || b.index[id].Project != e.project || !ok ||
			p.ID == session.GeneralProject || p.Path != discoveryPath(n.Path) ||
			e.current.State != "running" || e.current.TID == "" || e.native.tid != e.current.TID {
			return nil
		}
		target = e
	}
	return target
}

func (e *engine) noteNativeEnd(end nativeEnd) {
	r := &e.native
	if r.pre.call != "" {
		// An ID may be reused by a later turn. A result with different
		// input or even a one-sided missing prompt belongs elsewhere.
		if r.pre.call == end.call && (end.fromMod ||
			r.pre.input == end.input && r.pre.prompt == end.prompt) {
			e.resetNativeCall()
		}
		return
	}
	// On restart, a heartbeat may tell us the call before we can verify
	// the original marker. Do not retire it on a call ID alone.
	if r.ended == nil {
		r.ended = make(map[nativeEnd]bool)
	}
	if len(r.ended) >= 128 {
		r.blocked = true
		e.resetNativeCall()
		return
	}
	r.ended[end] = true
	if end.fromMod && (r.pending == end.call || r.stage.call == end.call) {
		e.resetNativeCall()
	}
}

func (b *bridge) nativeReviewEvent(e *engine, v event, op string) any {
	if !b.nativeReviewsEnabled() || isCLI(v.ID) || v.peerPID <= 1 || !nativeCallID.MatchString(v.Call) ||
		e.current.TID != v.TID || v.TID == "" || e.current.State != "running" || b.stopped {
		return nil
	}
	r := &e.native
	if r.pid != v.peerPID {
		return nil
	}
	if op == "/native-close" {
		if r.tid != v.TID || b.engines[v.ID] != e || e.sid != v.SID || e.project != v.Project ||
			b.index[v.ID].Project != v.Project {
			return nil
		}
		e.noteNativeEnd(nativeEnd{call: v.Call, fromMod: true})
		return struct{}{}
	}
	if b.live(v.ID) != e {
		return nil
	}
	if r.tid != v.TID {
		e.resetNativeCall()
		*r = nativeReviewState{pid: v.peerPID, tid: v.TID}
	}
	if r.blocked || v.Command && v.Edit || !v.Edit && v.Old != "" || len(v.Content) > 16384 || len(v.Old) > 16384 {
		return nil
	}
	tool := "Write"
	switch {
	case v.Command:
		tool = "Bash"
	case v.Edit:
		tool = "Edit"
	case v.Read:
		tool = "Read"
	case v.WebFetch:
		tool = "WebFetch"
	}
	if v.OutsideSandbox && (!v.Command || !b.cfg.OutsideSandbox) ||
		v.Read && (v.Command || v.Edit || v.WebFetch || v.Content != "" || b.cfg.SessionReadRoot == "" && !b.cfg.dynamicDirectory("Read")) ||
		v.WebFetch && (v.Command || v.Edit || !b.cfg.WebFetchApprovals) {
		return nil
	}
	if v.WebFetch {
		if _, _, valid := webTarget(v.Path); !valid {
			return nil
		}
	}
	if (v.Read && b.boundProject(v.Project) == nil) || (v.WebFetch || v.OutsideSandbox) && b.cfg.scopeProject(v.Project) == nil {
		return nil
	}
	if r.stage.call != "" || r.pre.call != "" && r.pre.call != v.Call {
		r.blocked = true
		e.resetNativeCall()
		return nil
	}
	input := nativeInput(tool, v.Path, v.Old, v.Content, v.OutsideSandbox)
	if r.pre.call == "" && r.seen[input] {
		return nil
	}
	r.stage = nativeCandidate{call: v.Call, input: input, at: time.Now()}
	return map[string]bool{"staged": true}
}

func (b *bridge) serveNativeReview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	peer, _ := r.Context().Value(planPeerKey{}).(int)
	fields := planHookFields(r.Body, nativeHookInLimit, "scope", "offer", "outsideSandbox", "sid", "path", "phase", "prompt", "call", "ppid", "nonce", "tool", "file", "content", "old", "token", "received")
	var n nativeHookNote
	if len(fields) != 0 && peer > 1 {
		data, _ := json.Marshal(fields)
		if json.Unmarshal(data, &n) == nil {
			if out := b.nativeReviewStep(r.Context(), n, peer); out != nil {
				_ = json.NewEncoder(w).Encode(out)
				return
			}
		}
	}
	_ = json.NewEncoder(w).Encode(struct{}{})
}

func (b *bridge) nativeTarget(n nativeHookNote) (string, bool) {
	prop, ok := n.proposal()
	if !ok || prop.Scope != b.cfg.hookScope(n.Tool).forFile(n.File) || (n.Phase != "request" && n.Offer != "") {
		return "", false
	}
	root, path := b.cfg.WriteRoot, n.File
	switch n.Tool {
	case "Read", "WebFetch":
		if n.Old != "" || len(n.Content) > 16384 || prop.Scope.Tool != n.Tool {
			return "", false
		}
		if n.Tool == "WebFetch" {
			_, _, ok := webTarget(n.File)
			return n.File, ok && n.Content != ""
		}
		return n.File, n.Content == "" && discoveryPath(n.File) == n.File &&
			prop.Scope.matchesFile(n.File)
	case "Edit":
		root = b.cfg.EditRoot
	case "Bash":
		if n.File != "" {
			return "", false
		}
		root, path = b.cfg.CommandRoot, b.cfg.CommandRoot
	case "Write":
	default:
		return "", false
	}
	if prop.Scope.Dynamic && prop.Scope.matchesFile(path) {
		root = discoveryPath(n.Path)
	}
	return discoveryPath(path), root != "" && root == discoveryPath(n.Path) && path != "" &&
		(n.Tool == "Edit" || n.Old == "") && len(n.Content) <= 16384 && len(n.Old) <= 16384
}

func (b *bridge) nativeReviewStep(ctx context.Context, n nativeHookNote, peer int) map[string]string {
	path, ok := b.nativeTarget(n)
	if !ok || !b.nativeReviewsEnabled() || ctx.Err() != nil || peer <= 1 || n.Parent <= 1 || peer == n.Parent ||
		!planHookUUID(n.SID) || n.Prompt != "" && !planHookUUID(n.Prompt) || n.Call != "" && !nativeCallID.MatchString(n.Call) {
		return nil
	}
	input := nativeInput(n.Tool, path, n.Old, n.Content, n.OutsideSandbox)
	if n.Phase != "request" {
		if n.Call == "" || n.Token != "" || n.Received != "" || n.Nonce != "" {
			return nil
		}
		b.mu.Lock()
		defer b.unlockReviews()
		if n.Phase == "post" || n.Phase == "failure" {
			if e := b.nativeEndEngine(n); e != nil && !b.stopped && ctx.Err() == nil {
				e.noteNativeEnd(nativeEnd{call: n.Call, prompt: n.Prompt, input: input})
			}
			return nil
		}
		if n.Phase != "pre" {
			return nil
		}
		e := b.planEngine(n.SID)
		if e == nil || e.native.pid != n.Parent || e.current.State != "running" {
			return nil
		}
		project, exists := b.project(e.project)
		if !exists || project.ID == session.GeneralProject || project.Path != discoveryPath(n.Path) {
			return nil
		}
		if n.Scope != "" {
			selected := b.boundProject(e.project)
			if selected == nil || hintIdentity(*selected) != selected.ScopeIdentity {
				return nil
			}
		}
		r := &e.native
		if r.tid != e.current.TID {
			e.resetNativeCall()
			*r = nativeReviewState{pid: n.Parent, tid: e.current.TID}
		}
		if r.seen == nil {
			r.seen = make(map[[32]byte]bool)
		}
		if r.pre.call != "" || r.stage.call != "" && r.stage.call != n.Call || len(r.seen) >= 128 {
			e.resetNativeCall()
			r.blocked = true
			return nil
		}
		// A sequential repeat is ambiguous only for this input. The Mod
		// also withholds its stage, so do not leave a dangling preflight.
		if r.seen[input] {
			return nil
		}
		r.seen[input] = true
		r.pre = nativeCandidate{call: n.Call, prompt: n.Prompt, input: input, at: time.Now()}
		return nil
	}
	if !planHookUUID(n.Nonce) || n.Token != "" && !pendingToken.MatchString(n.Token) ||
		n.Received != "" && (n.Token == "" || n.finalReply(n.Received) == planHookPass) {
		return nil
	}
	response := func(choice string) map[string]string {
		return map[string]string{"nonce": n.Nonce, "token": n.Token, "choice": choice}
	}
	// A short rendezvous covers the next Mod heartbeat. The user's wait
	// happens in the original native callback, with no timer in the phone.
	start := time.Now()
	for {
		b.mu.Lock()
		if ctx.Err() != nil {
			b.mu.Unlock()
			return nil
		}
		e := b.planEngine(n.SID)
		if e == nil || e.native.pid == 0 || e.native.pending == "" {
			stopped := b.stopped
			recoverable := e == nil || e.native.pid == 0 || e.native.pid == n.Parent && e.current.State == "running" && !e.native.blocked
			b.mu.Unlock()
			if !recoverable || n.Received != "" {
				return nil
			}
			if n.Token != "" {
				if !stopped {
					info, err := os.Lstat(b.pendingPath(n.Token))
					if err != nil || !markerFile(info) {
						return nil
					}
				}
				return response("retry")
			}
			if stopped || time.Since(start) > 3*time.Second {
				return nil
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(60 * time.Millisecond):
			}
			continue
		}
		r := &e.native
		call := r.pending
		b.mu.Unlock()
		enabled := b.planEnabled()
		b.mu.Lock()
		project, exists := b.project(e.project)
		if !enabled || ctx.Err() != nil || b.planEngine(n.SID) != e || call != r.pending ||
			!exists || project.ID == session.GeneralProject || project.Path != discoveryPath(n.Path) ||
			r.pid != n.Parent || r.blocked || !e.mode.available || e.mode.value != "default" ||
			e.current.State != "running" || e.current.TID != r.tid || n.Call != "" && n.Call != call {
			b.mu.Unlock()
			return nil
		}
		// A valid pending marker can replace absent preflight evidence on a
		// fresh bridge, never contradictory input or a different prompt.
		if r.pre.call != "" && (r.pre.call != call || r.pre.prompt != n.Prompt || r.pre.input != input) ||
			r.stage.call != "" && (r.stage.call != call || r.stage.input != input) {
			b.mu.Unlock()
			return nil
		}
		if n.Token == "" && (r.stage.call == "" || r.pre.call == "" || time.Since(r.pre.at) > 30*time.Second ||
			time.Since(r.stage.at) > 30*time.Second || e.ask != nil) {
			b.mu.Unlock()
			return nil
		}
		// Bind recovery to the original hook process AND engine, rather than
		// accepting a replacement callback with the same text.
		binding, _ := json.Marshal([]any{n.Nonce, peer, n.Parent, n.Prompt})
		prop, _ := n.proposal()
		v := event{Read: n.Tool == "Read", WebFetch: n.Tool == "WebFetch", OutsideSandbox: n.OutsideSandbox, nativeScope: prop, SID: n.SID, Project: e.project, TID: r.tid, Call: call, Path: path,
			Content: n.Content, Old: n.Old, Command: n.Tool == "Bash", Edit: n.Tool == "Edit",
			HostManaged: true, Review: &reviewReport{Token: n.Token}, nativeBinding: string(binding)}
		for id, target := range b.engines {
			if target == e {
				v.ID = id
				break
			}
		}
		a := e.ask
		if a != nil && (!a.matches(v) || a.recovery == nil) {
			b.mu.Unlock()
			return nil
		}
		if n.Received != "" {
			if a == nil || !a.delivered || !a.recovery.consumed || a.choice != n.Received ||
				!a.offers(a.choice) || !e.matchesNativeReview(a) || a.choice != "deny" && !b.recheckReview(e, a) ||
				ctx.Err() != nil || !a.live() || a.recovery.confirmed || a.recovery.abandoned {
				b.mu.Unlock()
				return nil
			}
			a.recovery.confirmed = true
			close(a.recovery.receipt)
			b.mu.Unlock()
			return response("received")
		}
		if a == nil || a.choice == "" {
			a = b.challengeLocked(v)
			if a == nil {
				b.unlockReviews()
				return nil
			}
		}
		if r.ended[nativeEnd{call: call, fromMod: true}] || r.ended[nativeEnd{call: call, prompt: n.Prompt, input: input}] {
			e.resetNativeCall()
			b.unlockReviews()
			return nil
		}
		if n.Token == "" {
			n.Token = a.recovery.token
			b.mu.Unlock()
			return response("wait")
		}
		// After daemon restart only the verified original callback can
		// restore correlation for future terminal events.
		if r.pre.call == "" {
			r.pre = nativeCandidate{call: call, prompt: n.Prompt, input: input, at: time.Now()}
		}
		if r.seen == nil {
			r.seen = make(map[[32]byte]bool)
		}
		r.seen[input] = true
		done := a.done
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(2 * time.Second):
			return response("wait")
		case <-done:
			enabled := b.planEnabled()
			b.mu.Lock()
			defer b.mu.Unlock()
			if b.stopped && a.choice == "retry" {
				return response("retry")
			}
			if b.live(v.ID) != e || e.ask != a || !a.recovery.consumed || !enabled ||
				!a.offers(a.choice) || !e.matchesNativeReview(a) || a.choice != "deny" && !b.recheckReview(e, a) ||
				ctx.Err() != nil || !a.live() || a.recovery.abandoned || a.delivered {
				return nil
			}
			a.delivered = true
			return response(a.choice)
		}
	}
}
