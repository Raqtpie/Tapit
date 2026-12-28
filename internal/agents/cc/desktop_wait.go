package cc

import "time"

// A desktop-only wait is a short-lived observation. No native request ID,
// decision, target, network inference, or grant can be derived from it.
type desktopWaitState struct {
	pid       int
	tid       string
	at        time.Time
	confirmed bool
}

func (b *bridge) desktopWaitEnabled() bool {
	return checkDesktopHost() == nil && b.cfg.Launch == nil
}

func (e *engine) desktopWaitEligible() bool {
	if e.current.State != "running" || e.current.TID == "" || e.current.TID == "idle" ||
		e.hasQuestion() || e.exit != nil || e.exitOffer != nil ||
		e.job != nil {
		return false
	}
	if a := e.ask; a != nil {
		// A command can still be running after its native decision. A new
		// independent desktop wait during that call is not the first card.
		return a.nativeBinding != "" && a.choice != "" && a.choice != "deny" &&
			a.recovery != nil && a.recovery.confirmed
	}
	return true
}

// Called once per bound main-session heartbeat under b.mu. A missing
// observation clears the signal, including on a pre-upgrade Mod.
func (b *bridge) observeDesktopWait(e *engine, v event) {
	prior := e.desktopWait
	e.desktopWait = desktopWaitState{}
	if !v.DesktopWait || !b.desktopWaitEnabled() || v.peerPID <= 1 || v.NativeIdle ||
		!localID.MatchString(v.ID) || !planHookUUID(v.SID) || v.SID != e.sid || v.Project != e.project ||
		v.Turn == nil || v.Turn.State != "running" || v.Turn.TID != e.current.TID ||
		v.Question != nil || v.PendingCall != "" && !v.NativePending || !e.desktopWaitEligible() ||
		b.live(v.ID) != e || b.planEngine(v.SID) != e {
		return
	}
	now := time.Now()
	e.desktopWait = desktopWaitState{pid: v.peerPID, tid: e.current.TID, at: now,
		confirmed: prior.pid == v.peerPID && prior.tid == e.current.TID && now.Sub(prior.at) <= modeTTL}
}

func (b *bridge) desktopWaiting(e *engine, id string) bool {
	w := e.desktopWait
	return w.confirmed && b.desktopWaitEnabled() && localID.MatchString(id) &&
		w.pid > 1 && w.tid == e.current.TID && time.Since(w.at) <= modeTTL &&
		e.desktopWaitEligible() && b.planEngine(e.sid) == e
}
