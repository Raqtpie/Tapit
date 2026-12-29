package cc

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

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
	desktopLocation // working directory, never the stale Desktop listing
	project         string
	sid             string          // only a report from this engine can bind a checkout
	listed          desktopLocation // sidebar still lists the main tree or an earlier checkout
	pid             int             // Unix peer that proved the discrepancy
	pinned          bool            // Tapit created this checkout and verified the first turn
}

// Read one bounded, user-owned regular file, never a symlink or device.
func checkoutRecord(dir, name string, limit int64) []byte {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer r.Close()
	st, err := r.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || !singleLink(st) || !pendingOwner(st) || st.Size() > limit {
		return nil
	}
	f, err := openSource(r, name)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	now, statErr := f.Stat()
	if err != nil || int64(len(b)) > limit || statErr != nil || !sameSource(st, now) {
		return nil
	}
	return b
}

func gitLink(dir, name string) string {
	b := checkoutRecord(dir, name, 4112)
	return strings.TrimSuffix(strings.TrimSuffix(string(b), "\n"), "\r")
}

// Only the socket peer's own registration can corroborate an engine root
// different from get_session(self). Never search sessions by title or path.
func confirmsDesktopEngine(v event, path string) bool {
	home, err := os.UserHomeDir()
	if err != nil || v.peerPID <= 1 || path == "" {
		return false
	}
	dir := filepath.Join(home, ".claude", "sessions")
	if hintIdentity(project{Path: dir}) == "" {
		return false
	}
	var record struct {
		PID     int    `json:"pid"`
		Desktop string `json:"hostSessionId"`
		Engine  string `json:"sessionId"`
		CWD     string `json:"cwd"`
	}
	raw := checkoutRecord(dir, strconv.Itoa(v.peerPID)+".json", 16<<10)
	return json.Unmarshal(raw, &record) == nil && record.PID == v.peerPID &&
		record.Desktop == v.ID && record.Engine == v.SID && discoveryPath(record.CWD) == path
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

// EnterWorktree can leave the main tree in the sidebar. A restored chat
// may also move from one checkout to another. The live destination must
// always be a verified checkout of that same repo, bound to both IDs.
func (r *desktopResolver) workspace(v event, listed desktopLocation) desktopLocation {
	if listed.path == "" || listed.path == discoveryPath(v.Path) {
		return listed
	}
	live := r.resolve(v.Path)
	if live.path == live.root || live.identity == "" ||
		live.root != listed.root || !confirmsDesktopEngine(v, live.path) {
		return desktopLocation{}
	}
	return live
}

func (co desktopCheckoutBinding) current() bool {
	return co.identity == hintIdentity(project{Path: co.path}) &&
		(co.listed.path == "" || co.listed.identity == hintIdentity(project{Path: co.listed.path}))
}

func (co desktopCheckoutBinding) linked() bool {
	return checkoutProject(co.path) == co.root &&
		(co.listed.path == "" || co.listed.path == co.root || checkoutProject(co.listed.path) == co.root)
}

// A sibling may only supply the initial hint. Replacing a live engine requires
// the old process to have gone quiet and all outstanding work to be released.
func (b *bridge) canBindWorkspace(v event, live desktopLocation) bool {
	prev := b.discovered.checkouts[v.ID]
	if prev.pinned && prev.desktopLocation != live {
		return false
	}
	if prev.sid == "" || prev.desktopLocation == live && (prev.pid == 0 || prev.pid == v.peerPID) {
		return true
	}
	if prev.path == live.path && prev.identity != live.identity {
		return false
	}
	if e := b.engines[v.ID]; e != nil {
		b.pruneEngine(v.ID, e, time.Now(), engineTTL)
	}
	return b.engines[v.ID] == nil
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
			co.sid != b.engines[id].sid || !co.current() || !co.linked() {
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
	// A Tapit-created checkout stays pinned to its verified binding. Creating
	// a normal session never authorizes a later switch to a different path.
	if other := b.created[id]; other != "" {
		co := b.discovered.checkouts[id]
		if other != projectID || co.pinned && co.desktopLocation != loc || !co.pinned && loc.root != loc.path {
			return false
		}
	}
	if co, ok := b.discovered.checkouts[id]; ok {
		if co.project != projectID || co.desktopLocation != loc && co.listed != loc {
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
