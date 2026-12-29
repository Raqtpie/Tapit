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

func (e *engine) observePromptSuggestion(v event) {
	e.canPromptSuggestion = v.CanPromptSuggestion && localID.MatchString(v.ID)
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
