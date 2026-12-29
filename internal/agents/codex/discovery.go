package codex

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

// Re-read the host's catalog. It is the authority for project membership,
// including removals and root changes. Never add a directory to Desktop.
func (c *client) nativeProjects(ctx context.Context) ([]nativeProject, error) {
	var out []nativeProject
	params := object{"limit": 100}
	cursors := map[string]bool{}
	for {
		var page page[nativeProject]
		if err := c.call(ctx, "project/list", params, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		next := page.NextCursor
		if next == "" {
			return out, nil
		}
		if cursors[next] {
			return nil, errUnavailable
		}
		cursors[next] = true
		params["cursor"] = next
	}
}

func (c *client) projectScope(ctx context.Context) ([]project, error) {
	if !c.cfg.DiscoverProjects {
		return c.cfg.Projects, nil
	}
	rows, err := c.nativeProjects(ctx)
	if err != nil {
		return nil, err
	}
	return discoveredScope(c.cfg, rows), nil
}

// One picker item per native project, one binding per actual working directory.
// A rename or reorder preserves the phone ID. Replacing a root invalidates it.
func discoveredScope(s settings, rows []nativeProject) []project {
	projects := make([]project, 0, len(rows)+len(s.Projects))
	ids := make(map[string]int)
	type owners struct{ count, solo int }
	dirs := make(map[string]owners)
	for _, r := range rows {
		ids[r.ID]++
	}
	for _, r := range rows {
		if r.ID == "" || ids[r.ID] != 1 {
			continue
		}
		roots := make([]string, 0, len(r.Roots))
		seen := map[string]bool{}
		for _, root := range r.Roots {
			dir, e := directory(root.Path)
			if e != nil || seen[dir] {
				continue
			}
			seen[dir] = true
			roots = append(roots, dir)
		}
		name := strings.TrimSpace(r.Name)
		if name == "" {
			if len(roots) == 0 {
				continue
			}
			name = filepath.Base(roots[0])
		}
		// UUIDv5 is just a stable local identifier. No paths go to the phone.
		identity, _ := json.Marshal([]any{s.Generation, r.ID, roots})
		id := uuid.NewSHA1(uuid.NameSpaceURL, identity).String()
		// App Server permits named projects with no roots. Keep the group
		// even if all roots are temporarily unavailable, without giving it
		// a default cwd or the ability to start a thread.
		if len(roots) == 0 {
			projects = append(projects, project{ID: id, Name: name, Native: r.ID, detached: true})
			continue
		}
		for _, root := range roots {
			entry := dirs[root]
			entry.count++
			if len(r.Roots) == 1 {
				entry.solo++
			}
			dirs[root] = entry
			projects = append(projects, project{ID: id, Name: name, Dir: root, Native: r.ID, multi: len(r.Roots) > 1})
		}
	}
	// Some Desktop threads have no projectId. Prefer the sole single-root
	// owner of a shared cwd. Never duplicate a thread or guess between ties.
	for i, p := range projects {
		d := dirs[p.Dir]
		projects[i].requireID = p.detached || d.count > 1 && (d.solo != 1 || p.multi)
	}
	for _, p := range s.Projects {
		if p.general() && dirs[p.Dir].count == 0 && p.valid() {
			projects = append(projects, p)
		}
	}
	return projects
}

func (p project) sameBinding(q project) bool {
	return p.ID == q.ID && p.Dir == q.Dir && p.Native == q.Native && p.detached == q.detached && p.worktreeRoot == q.worktreeRoot && sameRelation(p.relation, q.relation)
}

// ProjectCount is a live diagnostic. A multi-root project counts once.
func (a *Adapter) ProjectCount(ctx context.Context) (int, error) {
	s, err := a.config()
	if err != nil {
		return 0, err
	}
	if !s.DiscoverProjects {
		return len(s.Projects), nil
	}
	c, err := a.connect(ctx, s)
	if err != nil {
		return 0, err
	}
	defer c.shutdown()
	scope, err := c.projectScope(ctx)
	if err != nil {
		return 0, err
	}
	ids := map[string]bool{}
	for _, p := range scope {
		ids[p.ID] = true
	}
	return len(ids), nil
}
