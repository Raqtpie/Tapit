package cc

import (
	"context"
	"time"

	"tapit/protocol/session"
)

// The picker is shared across readers, but an admitted request owns the
// exact offer it selected. A new list may omit busy parents without revoking
// that offer. The parent's own next poll still has the final say.
type startBinding struct {
	parent               parentOffer
	checkout             *startCheckout
	sourceDir, targetDir string
	mode                 string
	modeKnown            bool
	version              uint64
	deadline             time.Time
	done                 <-chan struct{}
}

func (s *startBinding) active() bool {
	if s == nil || !time.Now().Before(s.deadline) {
		return false
	}
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// Called with b.mu held. Bind the actual source checkout separately from
// the named target, including when both share a sidebar project ID.
func (b *bridge) startRoots(p parentOffer, target string) (string, string) {
	source, ok := b.desktopRoot(p.id, p.project)
	dest, known := b.creationTarget(target)
	if !ok || !known {
		return "", ""
	}
	sourceID := hintIdentity(project{Path: source})
	targetID := hintIdentity(dest)
	if root, ok := b.project(p.project); !ok || root.ScopeIdentity != "" && root.ScopeIdentity != hintIdentity(root) {
		return "", ""
	}
	if dest.ScopeIdentity != "" && dest.ScopeIdentity != targetID {
		return "", ""
	}
	return sourceID, targetID
}

func (b *bridge) startRootsMatch(c command) bool {
	source, target := b.startRoots(c.start.parent, c.Project)
	return c.start.sourceDir == source && c.start.targetDir == target
}

// Choose once under the same lock used to install e.job. A desktop
// command is never retried through another parent after handoff.
func (b *bridge) reserveStart(ctx context.Context, c *command) bool {
	if !b.cfg.Create || c.Project == "" || c.Model == "" && c.Effort != "" || ctx.Err() != nil {
		return false
	}
	p := b.chooseParent(session.Start{Project: c.Project, Model: c.Model, Effort: c.Effort, Permission: c.Mode, Worktree: c.Worktree})
	e := b.live(p.id)
	if e == nil || !localID.MatchString(p.id) {
		return false
	}
	source, target := b.startRoots(p, c.Project)
	if source == "" || target == "" {
		return false
	}
	c.ID, c.SID = p.id, e.sid
	timeout := commandTimeout
	if c.Model != "" || c.Mode != "" || c.Worktree != nil {
		c.Previous, c.PreviousLevel = p.model, p.effort
		c.FirstGate = b.cfg.UserPlugin && p.firstGate
		if c.FirstGate {
			// Allow the new Desktop engine to load, detach and verify
			// its settings before receiving its first user message.
			timeout = 16 * time.Second
		}
	}
	deadline := time.Now().Add(timeout)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	c.start = &startBinding{parent: p, sourceDir: source, targetDir: target, mode: e.mode.value,
		modeKnown: e.mode.available, version: e.mode.version, deadline: deadline, done: ctx.Done()}
	return c.start.active()
}

func (b *bridge) canStart(e *engine, c command) bool {
	s := c.start
	if !s.active() || !b.cfg.Create || e == nil || b.live(c.ID) != e || e.sid != c.SID || c.ID != s.parent.id ||
		e.startEpoch != s.parent.epoch || e.project != s.parent.project || e.mode.value != s.mode || e.mode.version != s.version ||
		s.modeKnown && !e.mode.available || !e.readyToCreate(c.Project) || !b.startRootsMatch(c) || !s.active() {
		return false
	}
	if c.Worktree != nil && (!c.FirstGate || !b.offersWorktree(e, c.Project)) {
		return false
	}
	if c.Mode != "" && (!c.FirstGate || !b.offersStartMode(e, c.Project, c.Mode) || e.selection.Model != c.Previous || e.selection.Effort != c.PreviousLevel) {
		return false
	}
	if c.Model == "" {
		return c.Effort == ""
	}
	return s.parent.backs(e, c.Project, c.Model, c.Effort)
}
