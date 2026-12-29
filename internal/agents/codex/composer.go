package codex

import (
	"context"
	"strings"

	"tapit/internal/display"
	"tapit/protocol/session"
)

// A menu or prediction belongs to the exact project, thread and terminal
// turn. None of these checks may resume a dormant conversation.
type inputTarget struct {
	project            project
	id, turnID, status string
}

func (a inputTarget) same(b inputTarget) bool {
	return a.project.sameBinding(b.project) && a.id == b.id && a.turnID == b.turnID && a.status == b.status
}

// The caller holds the thread's operation lock. The catalog establishes
// membership but can omit direct-input support even for a loaded thread.
func (c *client) idleInput(ctx context.Context, id, projectID string) (inputTarget, error) {
	var zero inputTarget
	if !c.management || id == "" || ctx.Err() != nil {
		return zero, errUnavailable
	}
	p, err := c.validate(ctx, id)
	if err != nil || p.ID != projectID || !p.valid() {
		return zero, errUnavailable
	}
	t, err := c.relationRead(ctx, p, id)
	if err != nil || t.Status.Type != "idle" || len(t.Status.ActiveFlags) != 0 ||
		t.CanAcceptDirectInput == nil || !*t.CanAcceptDirectInput ||
		(string(t.Source) != `"appServer"` && string(t.Source) != `"vscode"`) {
		return zero, errUnavailable
	}
	var queue page[struct{}]
	if c.call(ctx, "thread/queue/list", object{"threadId": id, "limit": 1}, &queue) != nil ||
		queue.Data == nil || len(queue.Data) != 0 || queue.NextCursor != "" {
		return zero, errUnavailable
	}
	var latest page[turn]
	params := object{"threadId": id, "itemsView": "notLoaded", "sortDirection": "desc", "limit": 1}
	if c.call(ctx, "thread/turns/list", params, &latest) != nil || len(latest.Data) != 1 || latest.Data[0].ID == "" {
		return zero, errUnavailable
	}
	last := latest.Data[0]
	status := last.Status
	switch last.Status {
	case "completed", "failed":
	case "interrupted":
		status = "cancelled"
	default:
		return zero, errUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.states[id]
	if ctx.Err() != nil || s != nil && (!s.project.sameBinding(p) || s.replaying || s.reviewing ||
		s.turnID != last.ID || s.status != status || len(s.pending) != 0 || len(s.questions) != 0 || len(s.deferred) != 0) {
		return zero, errUnavailable
	}
	return inputTarget{project: p, id: id, turnID: last.ID, status: last.Status}, nil
}

const predictionPrompt = "Suggest one likely next message from the user, in the user's language. Return only a short single line of plain text without quotes, commands, approvals or private details. Do not call tools or perform any actions. If uncertain, return NONE."

func (c *client) predictionTarget(ctx context.Context, q session.Predict) (inputTarget, error) {
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return inputTarget{}, err
	}
	defer unlock()
	target, err := c.idleInput(ctx, id, q.Project)
	if err != nil || target.turnID != q.TurnID || target.status != "completed" {
		return inputTarget{}, errUnavailable
	}
	return target, nil
}

func (c *client) Predict(ctx context.Context, q session.Predict) (session.Prediction, error) {
	var zero session.Prediction
	if !q.Valid() {
		return zero, errUnavailable
	}
	target, err := c.predictionTarget(ctx, q)
	if err != nil {
		return zero, err
	}

	// Never hold up an actual send while the sample is running. The host
	// checks expectedTurnId atomically and we discard results that arrive
	// after another turn, a project change or a pending user interaction.
	params := object{"threadId": target.id, "expectedTurnId": q.TurnID, "prompt": predictionPrompt,
		"stream": false, "allowInProgressTurn": false, "disableMcp": true, "interruptOnCancel": true}
	var sample struct {
		SourceTurnID string
		Text         *string
	}
	if c.call(ctx, "thread/sample", params, &sample) != nil || sample.SourceTurnID != q.TurnID || ctx.Err() != nil {
		return zero, errUnavailable
	}
	current, err := c.predictionTarget(ctx, q)
	if err != nil || !current.same(target) {
		return zero, errUnavailable
	}
	result := session.Prediction{SessionID: q.SessionID, Project: q.Project, TurnID: q.TurnID}
	if sample.Text != nil {
		result.Text = strings.TrimSpace(*sample.Text)
		if !result.Valid() || result.Text == "NONE" || strings.HasPrefix(result.Text, "!") || !display.SafeText(result.Text) {
			result.Text = ""
		}
	}
	return result, nil
}
