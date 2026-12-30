package cc

import (
	"time"

	"tapit/internal/display"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// An observation from the bound Desktop Mod, never a prompt to submit.
// The private epoch changes even when a resumed engine keeps its session ID.
type nativePrompt struct {
	Epoch, TID, Text string
}

// The Mod reports two booleans for this binding. Acceptance and reads
// come only from the bridge. None of these diagnostics authorize a hint.
type promptSignals struct {
	Epoch           string
	Received, Shown bool
	accepted, read  bool
}

func (e *engine) observePromptSignals(s promptSignals) {
	if !e.canPromptSuggestion || s.Epoch == "" || s.Epoch != e.startEpoch || s.Shown && !s.Received {
		e.promptSignals = promptSignals{}
		return
	}
	// A reloaded Mod can start reporting from zero on the same engine.
	if s.Shown && s.Epoch == e.promptSignals.Epoch {
		s.accepted, s.read = e.promptSignals.accepted, e.promptSignals.read
	}
	e.promptSignals = s
}

func (e *engine) observePromptSuggestion(v event) {
	e.canPromptSuggestion = v.CanPromptSuggestion && localID.MatchString(v.ID)
	e.observePromptSignals(v.PromptSignals)
	p := v.PromptSuggestion
	if !e.canPromptSuggestion || p == nil || p.Epoch == "" || p.Epoch != e.startEpoch ||
		v.Turn == nil || p.TID != v.Turn.TID || p.TID == "" || p.TID == "idle" || p.TID != e.current.TID ||
		v.Turn.State != "completed" || e.current.State != "completed" || v.Turn.ApprovalExpired || e.current.ApprovalExpired ||
		v.NativePending || v.DesktopWait || v.PendingCall != "" || v.Question != nil || !managementIdle(e) ||
		p.Text == "" || !message.ValidPromptSuggestion(p.Text) || !display.SafeText(p.Text) {
		e.promptSuggestion = nativePrompt{}
		return
	}
	if e.promptSuggestion != *p {
		e.promptSuggestion = *p
		e.promptShown = time.Now()
	}
	if e.promptSignals.Shown {
		e.promptSignals.accepted = true
	}
}

func (b *bridge) visiblePromptSuggestion(e *engine, q session.Read) string {
	p := e.promptSuggestion
	if !e.canPromptSuggestion || p.Text == "" || p.Epoch != e.startEpoch || p.TID != e.current.TID ||
		q.TurnID != "" && q.TurnID != p.TID || time.Since(e.promptShown) >= 30*time.Second ||
		!managementIdle(e) || e.job != nil || b.managing[q.SessionID] != nil {
		return ""
	}
	root, ok := b.desktopRoot(q.SessionID, e.project)
	if !ok || e.observations.rootID == "" || hintIdentity(project{Path: root}) != e.observations.rootID {
		return ""
	}
	return p.Text
}
