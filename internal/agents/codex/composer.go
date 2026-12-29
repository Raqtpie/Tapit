package codex

import (
	"context"
	"slices"
)

// This metadata comes from the already open Desktop subscription. Never
// resume a dormant thread just to discover commands.
type commandSettings struct {
	DisabledPluginIDs []string
	CollaborationMode struct{ Mode string }
}

func (s commandSettings) same(other commandSettings) bool {
	return s.CollaborationMode == other.CollaborationMode && slices.Equal(s.DisabledPluginIDs, other.DisabledPluginIDs)
}

// The slash action changes an existing native mode. It does not start a
// turn, change permissions, or replace the current model with a preset.
func (c *client) togglePlan(ctx context.Context, target inputTarget) (string, error) {
	before, err := c.readSettings(ctx, target.id, true)
	if err != nil || !before.model.Writable || before.collaboration != target.options.CollaborationMode.Mode {
		return "", errUnavailable
	}
	var mode, text string
	switch before.collaboration {
	case "default":
		mode, text = "plan", "已开启计划模式"
	case "plan":
		mode, text = "default", "已退出计划模式"
	default:
		return "", errUnavailable
	}
	current, err := c.commandTarget(ctx, target.id, target.project.ID, target.side)
	if err != nil || !target.same(current) {
		return "", errUnavailable
	}
	var effort any
	if before.model.Effort != "" {
		effort = before.model.Effort
	}
	fields := object{"collaborationMode": object{"mode": mode, "settings": object{
		"model": before.model.Model, "reasoning_effort": effort, "developer_instructions": nil,
	}}}
	after, err := c.updateSettings(ctx, target.id, before.model.Revision, fields)
	if err != nil || after.collaboration != mode || after.key != before.key || after.provider != before.provider ||
		after.model.Model != before.model.Model || after.model.Effort != before.model.Effort {
		return "", errUnavailable
	}
	return text, nil
}

// A command menu belongs to the exact project, thread and current
// turn. Only an attached side chat may start alongside a running turn. None of these checks may resume a dormant conversation.
type inputTarget struct {
	side               bool
	project            project
	id, turnID, status string
	options            commandSettings
}

func (a inputTarget) same(b inputTarget) bool {
	return a.side == b.side && a.project.sameBinding(b.project) && a.id == b.id && a.turnID == b.turnID &&
		a.status == b.status && a.options.same(b.options)
}

// The caller holds the thread's operation lock. The catalog establishes
// membership but can omit direct-input support even for a loaded thread.
func (c *client) commandTarget(ctx context.Context, id, projectID string, includeSide bool) (inputTarget, error) {
	var zero inputTarget
	if !c.management || id == "" || ctx.Err() != nil {
		return zero, errUnavailable
	}
	p, err := c.validate(ctx, id)
	if err != nil || p.ID != projectID || !p.valid() {
		return zero, errUnavailable
	}
	t, err := c.relationRead(ctx, p, id)
	side := includeSide && c.cfg.Create && p.relation == nil && !p.inferred() && t.HistoryMode == "paginated"
	running := side && t.Status.Type == "active"
	if err != nil || (!running && t.Status.Type != "idle") || len(t.Status.ActiveFlags) != 0 ||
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
	if running != (last.Status == "inProgress") {
		return zero, errUnavailable
	}
	switch last.Status {
	case "inProgress":
		status = "running"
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
	target := inputTarget{side: side, project: p, id: id, turnID: last.ID, status: last.Status}
	if s != nil {
		target.options = s.policy.commands
	}
	return target, nil
}
