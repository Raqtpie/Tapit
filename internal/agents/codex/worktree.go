package codex

import (
	"context"
	"os"
	"slices"

	"tapit/internal/agents"
	"tapit/internal/agents/worktree"
	"tapit/internal/platform/fsutil"
	"tapit/protocol/session"
)

// A workspace picker never claims a Desktop chat directory. Require one
// registered, local root with exactly one owner in the live catalog.
func uniqueWorkspace(scope []project, id string) (project, bool) {
	p, ok := (settings{Projects: scope}).byID(id)
	if !ok || p.general() || !p.creatable() || p.multi || !p.valid() {
		return project{}, false
	}
	owners := 0
	for _, other := range scope {
		if other.ID == id || other.Native == p.Native || other.Dir == p.Dir {
			owners++
		}
	}
	return p, owners == 1
}

func (c *client) workspaceProject(ctx context.Context, id string) (project, error) {
	if !c.cfg.Create || id == "" || id == session.GeneralProject || c.cfg.worktreeDir == "" {
		return project{}, errUnavailable
	}
	var p project
	var ok bool
	if !c.cfg.DiscoverProjects {
		p, ok = uniqueWorkspace(c.cfg.Projects, id)
		if !ok {
			return project{}, errUnavailable
		}
	}
	rows, err := c.nativeProjects(ctx)
	if err != nil {
		return project{}, err
	}
	if c.cfg.DiscoverProjects {
		p, ok = uniqueWorkspace(discoveredScope(c.cfg, rows), id)
	}
	if !ok || !uniqueNativeRoot(p, rows) {
		return project{}, errUnavailable
	}
	return p, nil
}

func uniqueNativeRoot(p project, rows []nativeProject) bool {
	found := false
	for _, row := range rows {
		if row.ID == p.Native {
			if found || len(row.Roots) != 1 || row.Roots[0].Path != p.Dir {
				return false
			}
			found = true
			continue
		}
		for _, root := range row.Roots {
			if root.Path == p.Dir {
				return false
			}
		}
	}
	return found
}

func (c *client) Workspace(ctx context.Context, q session.WorkspaceRead) (session.Workspace, error) {
	var zero session.Workspace
	if !q.Valid() || q.Agent != "codex" {
		return zero, errUnavailable
	}
	p, err := c.workspaceProject(ctx, q.Project)
	if err != nil {
		return zero, err
	}
	current, branches, err := worktree.Inspect(ctx, p.Dir)
	if err != nil {
		return zero, errUnavailable
	}
	return session.Workspace{Agent: q.Agent, Project: q.Project, Current: current, Branches: branches}, nil
}

// No conversation, file or directory grants follow the repository to the
// checkout. Keep the sidebar ID but require the native project ID on every
// thread read, including after a reconnect.
func (p project) checkout(child string) project {
	p.worktreeRoot, p.Dir = p.Dir, child
	p.requireID, p.detached = true, true
	return p
}

// Pin both the native cwd and the sandbox's runtime workspace roots. In
// particular a project assignment alone must never select the main checkout.
func setCheckout(params object, dir string) {
	params["cwd"] = dir
	params["runtimeWorkspaceRoots"] = []string{dir}
	params["environments"] = []object{{"environmentId": "local", "cwd": dir, "runtimeWorkspaceRoots": []string{dir}}}
}

func checkoutIdentity(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return ""
	}
	id, ok := fsutil.IdentityAt(path, info)
	if !ok {
		return ""
	}
	return id.ID()
}

func (c *client) startWorkspace(ctx context.Context, q session.Start) (project, worktreeBinding, error) {
	var pin worktreeBinding
	if q.Worktree == nil {
		scope, err := c.projectScope(ctx)
		if err != nil {
			return project{}, pin, err
		}
		p, err := c.startProject(ctx, scope, q.Project)
		return p, pin, err
	}
	p, err := c.workspaceProject(ctx, q.Project)
	if err != nil {
		return project{}, pin, agents.ErrStartNotDispatched
	}
	root := checkoutIdentity(p.Dir)
	if root == "" {
		return project{}, pin, agents.ErrStartNotDispatched
	}
	child, err := worktree.Create(ctx, p.Dir, *q.Worktree)
	if err != nil {
		return project{}, pin, agents.ErrStartNotDispatched
	}
	pin = worktreeBinding{Project: p.ID, Native: p.Native, Root: p.Dir, Dir: child, RootID: root, DirID: checkoutIdentity(child)}
	if !pin.matches(p) {
		return project{}, pin, agents.ErrStartNotDispatched
	}
	return p.checkout(child), pin, nil
}

// thread/start is the only authoritative readback before the first turn
// materializes. Never send text, local image paths or a fallback turn if the
// host selected a different workspace, a remote environment or a busy thread.
func (c *client) verifyCheckout(ctx context.Context, pin worktreeBinding, w session.Worktree, t thread, cwd string, roots []string) bool {
	if cwd != pin.Dir || !slices.Equal(roots, []string{pin.Dir}) || len(t.Environments) != 1 || t.ForkedFromID != "" ||
		t.CanAcceptDirectInput != nil && !*t.CanAcceptDirectInput ||
		t.Status.Type != "idle" || len(t.Status.ActiveFlags) != 0 {
		return false
	}
	p, err := c.workspaceProject(ctx, pin.Project)
	return err == nil && pin.matches(p) && p.checkout(pin.Dir).matches(t) &&
		worktree.VerifyDetached(ctx, p.Dir, pin.Dir, w) == nil && ctx.Err() == nil
}
