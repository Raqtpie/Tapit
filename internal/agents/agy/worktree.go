package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"
	"tapit/internal/agents"
	"tapit/internal/agents/worktree"
	"tapit/internal/platform/fsutil"
	"tapit/protocol/session"
)

// These are private daemon <-> Link messages. The phone only sees branches
// and the resulting session, not the Desktop directories or environment ID.
type worktreeRoot struct {
	Project  string `json:"project"`
	Root     string `json:"root"`
	Identity string `json:"identity"`
	Owner    string `json:"owner"`
}

func (r worktreeRoot) valid(project string) bool {
	return r.Project == project && uuid.Validate(r.Owner) == nil && directoryMatches(r.Root, r.Identity)
}

func directoryMatches(path, identity string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path || identity == "" {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return false
	}
	id, ok := fsutil.IdentityAt(path, info)
	return ok && id.ID() == identity
}

func (c *Client) canWorktree(project string) bool {
	return c.WorktreeEnabled && c.CreateEnabled && c.sessionID == "projects" && uuid.Validate(project) == nil
}

func (c *Client) projectRoot(ctx context.Context, q session.WorkspaceRead) (worktreeRoot, error) {
	r, e := c.call(ctx, q.Kind(), q)
	b := r.Data.WorktreeRoot
	if e != nil || b == nil || !b.valid(q.Project) {
		return worktreeRoot{}, ErrUnavailable
	}
	return *b, nil
}

func (c *Client) Workspace(ctx context.Context, q session.WorkspaceRead) (session.Workspace, error) {
	var empty session.Workspace
	if !q.Valid() || q.Agent != "agy" || !c.canWorktree(q.Project) {
		return empty, ErrUnavailable
	}
	b, e := c.projectRoot(ctx, q)
	if e != nil {
		return empty, e
	}
	current, branches, e := worktree.Inspect(ctx, b.Root)
	if e != nil {
		return empty, ErrUnavailable
	}
	page := session.Workspace{Agent: q.Agent, Project: q.Project, Current: current, Branches: branches}
	after, e := c.projectRoot(ctx, q)
	if e != nil || after != b || !page.Valid() {
		return empty, ErrUnavailable
	}
	return page, nil
}

type worktreeCheck struct {
	worktreeRoot
	Phase         string           `json:"phase"`
	Worktree      session.Worktree `json:"worktree"`
	Child         string           `json:"child"`
	ChildIdentity string           `json:"child_identity"`
	SessionID     string           `json:"session_id"`
}

type worktreeGuard struct {
	project string
	request session.Worktree
	last    worktreeCheck
	source  string
}

// Check before creating anything, before binding the new environment and
// immediately before releasing the prompt. The same socket must stay open.
func (g *worktreeGuard) verify(ctx context.Context, check worktreeCheck) error {
	if g.request != check.Worktree || !check.valid(g.project) || ctx.Err() != nil {
		return ErrUnavailable
	}
	switch g.last.Phase {
	case "":
		if check.Phase != "create" || check.Child != "" || check.ChildIdentity != "" || check.SessionID != "" {
			return ErrUnavailable
		}
	case "create":
		if check.Phase != "bind" || check.worktreeRoot != g.last.worktreeRoot || check.SessionID != "" {
			return ErrUnavailable
		}
	case "bind":
		if check.Phase != "send" || check.worktreeRoot != g.last.worktreeRoot || check.Child != g.last.Child ||
			check.ChildIdentity != g.last.ChildIdentity || uuid.Validate(check.SessionID) != nil {
			return ErrUnavailable
		}
	default:
		return ErrUnavailable
	}
	current, branches, err := worktree.Inspect(ctx, check.Root)
	if err != nil || !slices.Contains(branches, session.Branch{Name: g.request.Base, Revision: g.request.Revision}) ||
		g.last.Phase != "" && current != g.source {
		return ErrUnavailable
	}
	g.source = current
	if check.Phase != "create" && (!directoryMatches(check.Child, check.ChildIdentity) ||
		worktree.Verify(ctx, check.Root, check.Child, g.request) != nil) {
		return ErrUnavailable
	}
	g.last = check
	return nil
}

func (c *Client) startWorktree(ctx context.Context, v session.Start) (session.Info, error) {
	var empty session.Info
	if !c.canWorktree(v.Project) || v.Worktree == nil {
		return empty, errors.Join(ErrUnavailable, agents.ErrStartNotDispatched)
	}
	guard := worktreeGuard{project: v.Project, request: *v.Worktree}
	r, err := c.exchange(ctx, "start.worktree", v, func(check worktreeCheck) error {
		if e := guard.verify(ctx, check); e != nil {
			err := &LinkError{Code: "worktree_unverified"}
			if guard.last.Phase == "" {
				return errors.Join(err, agents.ErrStartNotDispatched)
			}
			return err
		}
		return nil
	})
	if err != nil || r.Data.Created == nil || guard.last.Phase != "send" || r.Data.Created.Project != v.Project ||
		r.Data.Created.ID != guard.last.SessionID || !r.Data.Created.Created {
		if err == nil {
			err = ErrUnavailable
		}
		if guard.last.Phase == "" && r.Data.Created == nil && r.Data.NotSubmitted && !errors.Is(err, agents.ErrStartNotDispatched) {
			return empty, errors.Join(err, agents.ErrStartNotDispatched)
		}
		return empty, err
	}
	return *r.Data.Created, nil
}
