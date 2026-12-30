package cc

import (
	"context"
	"path/filepath"

	"tapit/internal/agents/worktree"
	"tapit/protocol/session"
)

// A user Mod with Desktop discovery is the only registration that may
// independently bind a new checkout. Never broaden an explicit path grant.
func (b *bridge) offersWorktree(e *engine, id string) bool {
	return id != "" && id != session.GeneralProject && b.cfg.Create && discoveryEnabled(b.cfg) &&
		e != nil && e.selection.FirstGate && e.selection.Worktree && e.targets(id)
}

func (b *bridge) worktreeRoot(id string) (project, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped || !b.cfg.Create || !discoveryEnabled(b.cfg) || id == session.GeneralProject {
		return project{}, false
	}
	p, ok := b.creationTarget(id)
	if !ok || p.checkDir(filepath.Dir(filepath.Dir(b.cfg.Socket))) != nil {
		return project{}, false
	}
	for _, parent := range b.order {
		if e := b.live(parent); e != nil && !isCLI(parent) && e.job == nil && b.offersWorktree(e, id) {
			return p, true
		}
	}
	return project{}, false
}

func (b *bridge) Workspace(ctx context.Context, q session.WorkspaceRead) (session.Workspace, error) {
	var out session.Workspace
	if ctx.Err() != nil || q.Agent != "cc" || !q.Valid() {
		return out, errInactive
	}
	p, ok := b.worktreeRoot(q.Project)
	if !ok {
		return out, errInactive
	}
	current, branches, err := worktree.Inspect(ctx, p.Path)
	if err != nil {
		return out, errInactive
	}
	fresh, ok := b.worktreeRoot(q.Project)
	if !ok || fresh.Path != p.Path || ctx.Err() != nil {
		return out, errInactive
	}
	out = session.Workspace{Agent: "cc", Project: q.Project, Current: current, Branches: branches}
	if !out.Valid() {
		return session.Workspace{}, errInactive
	}
	return out, nil
}

func (b *bridge) checkWorktreeStart(ctx context.Context, p project, w session.Worktree) bool {
	root, ok := b.worktreeRoot(p.ID)
	return ok && root.Path == p.Path && worktree.Check(ctx, p.Path, w) == nil
}

// Recheck the exact ref at the dispatch boundary. A branch may advance
// while the create command waits for its parent to poll.
func (b *bridge) checkReservedBase(j *command) bool {
	p, ok := b.creationTarget(j.Project)
	if !ok {
		return false
	}
	ctx, cancel := context.WithDeadline(context.Background(), j.start.deadline)
	defer cancel()
	spec := *j.Worktree
	b.mu.Unlock()
	err := worktree.Check(ctx, p.Path, spec)
	b.mu.Lock()
	return err == nil
}

// Kept only while a single first-prompt gate is in flight. Both the parent
// get_session readback and the child's own live checkout must match.
type startCheckout struct {
	id, sid string
	desktopLocation
}

// Git queries can take longer than a heartbeat. Never block the bridge or
// rely on pre-query evidence once the lock is reacquired.
func (b *bridge) verifyStartCheckout(parent *engine, j *command, dest desktopLocation) bool {
	ctx, cancel := context.WithDeadline(context.Background(), j.start.deadline)
	defer cancel()
	spec := *j.Worktree
	b.mu.Unlock()
	err := worktree.Verify(ctx, dest.root, dest.path, spec)
	b.mu.Lock()
	return err == nil && !b.stopped && b.engines[j.ID] == parent && parent.job == j && parent.sid == j.SID &&
		parent.startEpoch == j.start.parent.epoch && j.start.active() && b.startRootsMatch(*j) &&
		hintIdentity(project{Path: dest.path}) == dest.identity && checkoutProject(dest.path) == dest.root
}

// Reusing an existing sibling checkout would share its uncommitted changes,
// even when both checkouts have exactly the same base commit.
func (b *bridge) exclusiveStartCheckout(id string, loc desktopLocation) bool {
	if b.created[id] != "" {
		return false
	}
	for other, co := range b.discovered.checkouts {
		if other != id && (co.path == loc.path || co.identity == loc.identity) {
			return false
		}
	}
	return true
}

// The parent calls this after its native start and before detaching. A
// mismatched worktree must neither receive the prompt nor be detached.
func (b *bridge) confirmStartCheckout(parent *engine, v event) any {
	j, row := parent.job, v.CreatedCheckout
	if j == nil || j.Op != "create" || j.Worktree == nil || !j.FirstGate || !j.taken || j.confirming ||
		j.ID != v.ID || j.SID != v.SID || j.Key != v.Key || !j.start.active() || j.start.checkout != nil ||
		row == nil || row.ID == v.ID || row.WorktreePath == "" || v.CheckoutSID == v.SID ||
		v.CheckoutSID != "" && !localID.MatchString("local_"+v.CheckoutSID) {
		return nil
	}
	p, ok := b.creationTarget(j.Project)
	resolver := desktopResolver{cfg: b.cfg, cache: make(map[string]desktopLocation)}
	loc := resolver.location(*row)
	if !ok || loc.path == "" || loc.root != p.Path || loc.root == loc.path || loc.identity == j.start.sourceDir ||
		!b.matchesDesktopLocation(row.ID, j.Project, loc) || !b.verifyStartCheckout(parent, j, loc) ||
		j.start.checkout != nil || j.confirming || !b.matchesDesktopLocation(row.ID, j.Project, loc) ||
		!b.exclusiveStartCheckout(row.ID, loc) {
		return nil
	}
	j.start.checkout = &startCheckout{id: row.ID, sid: v.CheckoutSID, desktopLocation: loc}
	return map[string]bool{"confirmed": true}
}

func (b *bridge) boundStartCheckout(j *command, v event) bool {
	target := j.start.checkout
	co, ok := b.discovered.checkouts[v.ID]
	return target != nil && target.id == v.ID && (target.sid == "" || target.sid == v.SID) &&
		discoveryPath(v.Path) == target.path && ok && co.sid == v.SID && co.project == j.Project &&
		co.desktopLocation == target.desktopLocation && co.current() && co.linked() &&
		b.exclusiveStartCheckout(v.ID, co.desktopLocation)
}
