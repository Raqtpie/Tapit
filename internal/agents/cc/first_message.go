package cc

import (
	"slices"
	"time"

	"tapit/protocol/session"
)

// The only copy of the first prompt in the bridge is the in-flight command.
// Timeout, cancellation and engine replacement discard its rendezvous too.
type firstStart struct {
	turnBase, gateway string
	child             session.Info
	sid               string
	released          bool
	modeVersion       uint64
}

// Called under b.mu on the private Mod socket. The parent must have
// confirmed the detached Desktop ID. A marker in a transcript by itself
// is never sufficient to retrieve a message, even in the same project.
func (b *bridge) firstMessage(op string, v event) any {
	if !b.cfg.Create || !b.cfg.UserPlugin || !localID.MatchString(v.ID) ||
		v.SID == "" || v.Key == "" || !b.hintAllowed(v.ID, v.Project) || b.created[v.ID] != "" {
		return nil
	}
	if current := b.engines[v.ID]; current != nil && (current.sid != v.SID || current.project != v.Project) {
		return nil
	}
	for id, parent := range b.engines {
		j := parent.job
		if j == nil || j.Key != v.Key || !j.taken || !j.FirstGate || j.Op != "create" || j.Project != v.Project ||
			j.ID != id || parent.sid != j.SID || id == v.ID || v.SID == j.SID {
			continue
		}
		if !j.start.active() {
			return nil
		}
		a := j.first
		if a == nil {
			if op == "/first/claim" {
				return map[string]any{"wait": true, "remainingMs": max(int64(0), time.Until(j.start.deadline).Milliseconds())}
			}
			return nil
		}
		if !j.confirming || v.ID != a.child.ID || !b.accepts(a.child) || a.sid != "" && a.sid != v.SID {
			return nil
		}
		if j.Worktree != nil && op != "/first/cancel" {
			if !b.boundStartCheckout(j, v) {
				return nil
			}
			if op == "/first/release" || op == "/first/step" {
				if !b.verifyStartCheckout(parent, j, j.start.checkout.desktopLocation) ||
					!b.boundStartCheckout(j, v) || j.first != a || a.sid != v.SID || !j.confirming ||
					!b.accepts(a.child) || b.created[v.ID] != "" || !b.hintAllowed(v.ID, v.Project) {
					return nil
				}
			}
		}
		if op == "/first/claim" && a.sid == "" {
			a.sid = v.SID
			b.starts.Claimed++
			pick := map[string]string{"model": j.Model, "effort": j.Effort}
			if j.Worktree != nil {
				pick["worktree"] = "true"
			}
			// A new engine may not have polled for its own catalog yet.
			// Only the already claimed, exact parent offer can use this
			// metadata. No other model, level or message is transferred.
			source := j.start.parent
			if _, active := b.magpie.verified(source.model, time.Now()); active {
				id := j.Model
				if id == "" {
					id = source.model
				}
				if entry, ok := b.magpie.verified(id, time.Now()); ok && (j.Effort == "" || slices.Contains(entry.Levels, j.Effort)) &&
					(j.Model == "" || offered(source.models, id, j.Effort)) {
					pick["gateway"] = id
					a.gateway = entry.ID
				}
			}
			if j.Mode != "" {
				pick["permission"] = j.Mode
			}
			return pick
		}
		if a.sid != v.SID {
			return nil
		}
		if op == "/first/cancel" {
			switch v.FirstStage {
			case "identity", "claim", "settings", "picker", "model", "effort", "permission", "release":
				b.starts.LastFailureStage = v.FirstStage
			}
			parent.job = nil
			j.reply <- event{Key: j.Key}
			return struct{}{}
		}
		state := v.ModelState
		if state == nil || j.Model != "" && state.Model != j.Model || j.Model == "" && (j.Mode == "" && j.Worktree == nil || !safeModelID(state.Model)) {
			return nil
		}
		// Keep Desktop's level separate from an explicit first-turn override.
		// Both handoffs must match the confirmed gateway deployment, requested
		// level and unchanged Desktop setting.
		if v.TurnEffort != "" {
			entry, ok := b.magpie.verified(j.Model, time.Now())
			if !ok || !magpieAlias.MatchString(j.Model) || a.gateway == "" || a.gateway != entry.ID ||
				v.TurnEffort != j.Effort || !slices.Contains(entry.Levels, v.TurnEffort) ||
				!slices.Contains(effortLevels, state.Effort) || op == "/first/step" && state.Effort != a.turnBase {
				return nil
			}
		} else if a.turnBase != "" || j.Effort != "" && state.Effort != j.Effort {
			return nil
		}
		if j.Mode != "" && (!b.cfg.DesktopModes || !slices.Contains(desktopModes, j.Mode) || v.Mode == nil || v.Mode.Value != j.Mode || v.Mode.Version == nil || *v.Mode.Version > 1<<53-1) {
			return nil
		}
		switch op {
		case "/first/release":
			if a.released || !b.startRootsMatch(*j) || !j.start.active() || b.bindEngine(a.child, v.SID) == nil {
				return nil
			}
			if j.Mode != "" {
				a.modeVersion = *v.Mode.Version
			}
			if v.TurnEffort != "" {
				a.turnBase = state.Effort
			}
			a.child.Model = state.Model
			a.released = true
			b.starts.Released++
			return map[string]string{"text": j.Text}
		case "/first/step":
			target := b.live(v.ID)
			if !a.released || target == nil || target.sid != v.SID || state.Model != a.child.Model ||
				j.Mode != "" && *v.Mode.Version != a.modeVersion ||
				target.current.State != "running" || target.current.TID == "" || target.current.TID != v.TID {
				return nil
			}
			if j.Worktree != nil {
				co := b.discovered.checkouts[v.ID]
				co.pinned = true
				b.discovered.checkouts[v.ID] = co
			}
			child := a.child
			child.Effort = j.Effort
			parent.job = nil
			j.reply <- event{Key: j.Key, Created: &child, OK: true}
			return struct{}{}
		}
		return nil
	}
	return nil
}

// Only a user-level Mod that can hold the first prompt and independently
// check the target engine may offer initial permissions. Source permissions
// are a picker hint only. The new engine must grant the exact operation.
func (b *bridge) offersStartMode(e *engine, project, mode string) bool {
	return b.cfg.UserPlugin && b.cfg.Create && b.cfg.DesktopModes && e != nil && e.selection.FirstGate &&
		e.mode.available && time.Since(e.seen) <= modeTTL && len(e.startModels) > 0 && e.readyToCreate(project) &&
		(project == "" || e.targets(project)) && len(e.selection.StartPermissions) > 0 &&
		(mode == "" || slices.Contains(e.selection.StartPermissions, mode))
}

func (b *bridge) startModes(project string) []string {
	var out []string
	for _, m := range desktopModes {
		for _, e := range b.engines {
			if e.job == nil && b.offersStartMode(e, project, m) {
				out = append(out, m)
				break
			}
		}
	}
	return out
}
