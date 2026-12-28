package cc

import (
	"io"
	"os"
	"path/filepath"
	"strings"

	"tapit/protocol/session"
)

// These records go from the local Desktop Mod to its private socket only.
// They contain neither message text nor a caller-chosen project ID.
type desktopCatalogRow struct {
	ID           string `json:"id"`
	CWD          string `json:"cwd"`
	OriginCWD    string `json:"originCwd,omitempty"`
	WorktreePath string `json:"worktreePath,omitempty"`
	Archived     bool   `json:"isArchived,omitempty"`
	Remote       bool   `json:"isRemote,omitempty"`
}

type desktopLocation struct {
	path, identity string // actual session directory
	root           string // sidebar project
}

type desktopCheckoutBinding struct {
	desktopLocation
	project string
	sid     string // only a report from this engine can bind a checkout
}

// Read exactly one small Git linkage file. Never invoke git, enumerate
// worktrees, read a config, or accept symlinks / devices as pointers.
func gitLink(dir, name string) string {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer r.Close()
	st, err := r.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || !singleLink(st) || !pendingOwner(st) || st.Size() > 4112 {
		return ""
	}
	f, err := openSource(r, name)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4113))
	now, statErr := f.Stat()
	if err != nil || len(b) > 4112 || statErr != nil || !sameSource(st, now) {
		return ""
	}
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
}

// Git links a checkout to <repo>/.git/worktrees/<entry> and back to its
// exact .git file. Desktop can report originCwd as a *different* checkout
// of the same repository. A path fragment or originCwd alone isn't proof.
func checkoutProject(path string) string {
	link, ok := strings.CutPrefix(gitLink(path, ".git"), "gitdir: ")
	if !ok {
		return ""
	}
	admin := discoveryPath(link)
	worktrees := filepath.Dir(admin)
	git := filepath.Dir(worktrees)
	if admin == "" || filepath.Base(worktrees) != "worktrees" || filepath.Base(git) != ".git" ||
		hintIdentity(project{Path: admin}) == "" || discoveryPath(gitLink(admin, "gitdir")) != filepath.Join(path, ".git") {
		return ""
	}
	return filepath.Dir(git)
}

func desktopSpare(path string) bool {
	return strings.HasSuffix(filepath.Dir(path), "/.claude/spares")
}

// Resolve each distinct directory once per refresh. An explicitly selected
// folder keeps its original identity, including a named checkout.
type desktopResolver struct {
	cfg   settings
	cache map[string]desktopLocation
}

func (r *desktopResolver) resolve(path string) desktopLocation {
	path = discoveryPath(path)
	if path == "" || desktopSpare(path) {
		return desktopLocation{}
	}
	if loc, ok := r.cache[path]; ok {
		return loc
	}
	loc := desktopLocation{path: path, root: path}
	for _, p := range r.cfg.Projects {
		if p.Path == path {
			loc.identity = hintIdentity(p)
			r.cache[path] = loc
			return loc
		}
	}
	if loc.identity = discoveredIdentity(r.cfg, path); loc.identity != "" {
		st, err := os.Lstat(filepath.Join(path, ".git"))
		switch {
		case err == nil && !st.IsDir():
			loc.root = checkoutProject(path)
		case err != nil && !os.IsNotExist(err), strings.HasSuffix(filepath.Dir(path), "/.claude/worktrees"):
			// A stale or malformed checkout must not turn into a new root.
			loc.root = ""
		}
	}
	r.cache[path] = loc
	return loc
}

func (r *desktopResolver) location(row desktopCatalogRow) desktopLocation {
	if !localID.MatchString(row.ID) || row.Archived || row.Remote {
		return desktopLocation{}
	}
	loc := r.resolve(row.CWD)
	if loc.identity == "" || loc.root == "" || desktopSpare(loc.root) {
		return desktopLocation{}
	}
	if row.WorktreePath != "" {
		if discoveryPath(row.WorktreePath) != loc.path || loc.root == loc.path && checkoutProject(loc.path) == "" {
			return desktopLocation{}
		}
	}
	if row.OriginCWD != "" && discoveryPath(row.OriginCWD) != loc.path {
		origin := r.resolve(row.OriginCWD)
		if origin.identity == "" || origin.root != loc.root {
			return desktopLocation{}
		}
	}
	return loc
}

// Called with b.mu held. A checkout is never an alias for a tool grant
// or a fallback to the project's primary working tree.
func (b *bridge) desktopCheckout(id string) bool {
	_, ok := b.discovered.checkouts[id]
	return ok
}

func (b *bridge) desktopRoot(id, projectID string) (string, bool) {
	if isCLI(id) || !localID.MatchString(id) || b.index[id].Project != projectID || b.dormant[id] != "" {
		return "", false
	}
	p, ok := b.project(projectID)
	if !ok {
		return "", false
	}
	if co, found := b.discovered.checkouts[id]; found {
		if co.project != projectID || co.root != p.Path || co.sid == "" || b.engines[id] == nil ||
			co.sid != b.engines[id].sid || co.identity != hintIdentity(project{Path: co.path}) || checkoutProject(co.path) != p.Path {
			return "", false
		}
		return co.path, true
	}
	return p.Path, true
}

func (b *bridge) matchesDesktopLocation(id, projectID string, loc desktopLocation) bool {
	if prev := b.index[id].Project; prev != "" && prev != projectID {
		return false
	}
	if e := b.engines[id]; e != nil && e.project != projectID {
		return false
	}
	if other := b.created[id]; other != "" && (other != projectID || loc.root != loc.path) {
		return false
	}
	if co, ok := b.discovered.checkouts[id]; ok {
		if co.project != projectID || co.desktopLocation != loc {
			return false
		}
	} else if loc.root != loc.path && b.engines[id] != nil {
		return false
	}
	return (projectID != session.GeneralProject || loc.root == loc.path) && b.hintAllowed(id, projectID)
}

// A reconnect can reach /poll before the first discovery refresh. Never
// treat an unknown checkout as the primary project while waiting for that
// refresh. The caller requests a fresh catalog without binding the engine.
func (b *bridge) matchDesktopPoll(v event) bool {
	path := discoveryPath(v.Path)
	if path == "" {
		return false
	}
	if co, found := b.discovered.checkouts[v.ID]; found {
		return co.sid == v.SID && co.project == v.Project && co.path == path
	}
	p, ok := b.project(v.Project)
	return ok && p.Path == path
}
