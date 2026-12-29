package codex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"tapit/internal/agents/worktree"
)

// Explicit --project registrations admit only the exact registered cwd.
// Keep the one extra (thread, checkout) association across desktop and daemon
// restarts. The private directory is scoped to one installation generation.
// Its entries contain no prompt, title, raw thread ID or authorization.
type worktreeBinding struct {
	Project, Native, Root, Dir, RootID, DirID string
}

func (b worktreeBinding) matches(p project) bool {
	return b.Project == p.ID && b.Native == p.Native && b.Root == p.Dir &&
		b.RootID != "" && b.DirID != "" && b.RootID != b.DirID &&
		filepath.Dir(b.Dir) == filepath.Dir(b.Root) &&
		b.RootID == checkoutIdentity(b.Root) && b.DirID == checkoutIdentity(b.Dir)
}

// Another client or a local Git operation can change a checkout while a
// turn is waiting on thread/list, resume or an image read. Recheck the same
// directory identities and reciprocal links directly before dispatch.
func (c *client) currentCheckout(ctx context.Context, id string, p project) bool {
	if p.worktreeRoot == "" {
		return true
	}
	for relation := p.relation; relation != nil; relation = relation.parent {
		id = relation.owner
	}
	c.mu.Lock()
	pin := c.worktrees[worktreeKey(id)]
	c.mu.Unlock()
	root := project{ID: p.ID, Native: p.Native, Dir: p.worktreeRoot}
	return pin.Dir == p.Dir && pin.matches(root) && worktree.Linked(ctx, root.Dir, p.Dir) == nil
}

func worktreeKey(id string) string {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(id)).String()
}

func (s settings) worktreeRegistry(create bool) (*os.Root, error) {
	if s.worktreeDir == "" || !filepath.IsAbs(s.worktreeDir) {
		return nil, errUnavailable
	}
	if create {
		if err := os.Mkdir(s.worktreeDir, 0700); err != nil && !os.IsExist(err) {
			return nil, errUnavailable
		}
	}
	st, err := os.Lstat(s.worktreeDir)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		return nil, errUnavailable
	}
	return os.OpenRoot(s.worktreeDir)
}

func (s settings) loadWorktrees() map[string]worktreeBinding {
	if !s.Create || s.worktreeDir == "" {
		return nil
	}
	dir, err := s.worktreeRegistry(false)
	if err != nil {
		return nil
	}
	defer dir.Close()
	names, err := os.ReadDir(s.worktreeDir)
	if err != nil {
		return nil
	}
	pins := make(map[string]worktreeBinding)
	for _, entry := range names {
		name := entry.Name()
		if uuid.Validate(name) != nil {
			continue
		}
		// A broken record must not rebind its thread to the original checkout.
		pins[name] = worktreeBinding{}
		st, err := dir.Lstat(name)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() > 16<<10 {
			continue
		}
		var b worktreeBinding
		if data, err := dir.ReadFile(name); err == nil && json.Unmarshal(data, &b) == nil {
			pins[name] = b
		}
	}
	return pins
}

// Persist before turn/start. If the response is lost the original thread
// remains addressable, without replaying the creation or the first prompt.
func (c *client) rememberWorktree(id string, pin worktreeBinding) error {
	dir, err := c.cfg.worktreeRegistry(true)
	if err != nil {
		return err
	}
	defer dir.Close()
	key := worktreeKey(id)
	f, err := dir.OpenFile(key, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := errors.Join(json.NewEncoder(f).Encode(pin), f.Close()); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.worktrees == nil {
		c.worktrees = make(map[string]worktreeBinding)
	}
	c.worktrees[key] = pin
	return nil
}

func (c *client) indexFor(ctx context.Context, scope []project, id string) threadIndex {
	x := c.threadIndex(scope)
	c.mu.Lock()
	var pins map[string]worktreeBinding
	if len(c.worktrees) > 0 {
		if id == "" {
			pins = maps.Clone(c.worktrees)
		} else {
			key := worktreeKey(id)
			if pin, ok := c.worktrees[key]; ok {
				pins = map[string]worktreeBinding{key: pin}
			}
		}
	}
	c.mu.Unlock()
	if len(pins) == 0 {
		return x
	}
	var rows []nativeProject
	if !c.cfg.DiscoverProjects {
		rows, _ = c.nativeProjects(ctx)
	}
	x.worktrees = make(map[string]project)
	for key, pin := range pins {
		x.worktrees[key] = project{}
		p, ok := uniqueWorkspace(scope, pin.Project)
		if !ok || !pin.matches(p) || !x.discover && !uniqueNativeRoot(p, rows) ||
			worktree.Linked(ctx, p.Dir, pin.Dir) != nil {
			continue
		}
		x.worktrees[key] = p.checkout(pin.Dir)
		// Include this cwd in the native query only. Never insert it into
		// byDir, where it would also authorize unrelated conversations.
		x.dirs = append(x.dirs, pin.Dir)
	}
	return x
}
