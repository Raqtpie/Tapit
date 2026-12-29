package codex

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

// A threadIndex is built from one live catalog. It is never stored as an
// installation and cannot add create targets, file roots or projects.
type threadIndex struct {
	discover    bool
	generation  string
	projectless string
	dirs        []string
	byDir       map[string][]project
	byID        map[string]project
	worktrees   map[string]project
}

func (c *client) threadIndex(scope []project) threadIndex {
	index := threadIndex{
		discover:    c.cfg.DiscoverProjects,
		generation:  c.cfg.Generation,
		projectless: c.desktopChatRoot(),
		byDir:       map[string][]project{},
		byID:        map[string]project{},
	}
	for _, p := range scope {
		if p.Native != "" && index.discover {
			index.byID[p.Native] = p
		}
		if !p.valid() {
			continue
		}
		if _, ok := index.byDir[p.Dir]; !ok {
			index.dirs = append(index.dirs, p.Dir)
		}
		index.byDir[p.Dir] = append(index.byDir[p.Dir], p)
	}
	return index
}

func (x threadIndex) resolve(t thread) (project, bool) {
	if !t.localConversation() || !filepath.IsAbs(t.Cwd) || filepath.Clean(t.Cwd) != t.Cwd {
		return project{}, false
	}
	if x.worktrees != nil {
		if p, pinned := x.worktrees[worktreeKey(t.ID)]; pinned {
			return p, p.worktreeRoot != "" && p.matches(t)
		}
	}
	for _, p := range x.byDir[t.Cwd] {
		if p.matches(t) {
			return p, true
		}
	}
	if !x.discover {
		return project{}, false
	}
	var p project
	if t.ProjectID != "" {
		// The native assignment is authoritative, including a project
		// without a filesystem root. A missing project is never inferred.
		p = x.byID[t.ProjectID]
		p.requireID = true
	} else {
		// Walk lexical parents only. Stop at the closest declared root,
		// including an ambiguous one. Never inherit a general directory.
		for dir := t.Cwd; filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
			owners := x.byDir[dir]
			if len(owners) == 0 {
				continue
			}
			for _, owner := range owners {
				if !owner.general() && !owner.requireID {
					p = owner
					break
				}
			}
			if p.ID == "" {
				return project{}, false
			}
			break
		}
		if p.ID == "" && x.desktopChat(t.Cwd) {
			p = project{ID: session.GeneralProject, Name: "普通对话"}
		}
		if p.ID == "" && x.unassignedDesktopThread(t) {
			// This is a display group, never a host project or a create
			// target. Same-named folders still have distinct opaque IDs.
			key, _ := json.Marshal([]string{x.generation, "desktop-cwd", t.Cwd})
			p = project{ID: uuid.NewSHA1(uuid.NameSpaceURL, key).String(), Name: filepath.Base(t.Cwd)}
		}
	}
	if p.ID == "" {
		return project{}, false
	}
	// Bind only this thread's own canonical cwd. A symlink or missing
	// directory cannot turn a history record into access to another root.
	p.Dir = t.Cwd
	p.detached = true
	return p, p.valid() && p.matches(t)
}

func (p project) inferred() bool {
	return p.detached && !p.general() && p.Native == ""
}

// A missing projectId also occurs in unrelated IDE sessions. Only group
// local Desktop conversations returned by the current-account listing.
// Never reinterpret malformed chat paths, home itself or private profile
// directories as projects. Nothing here registers a filesystem root.
func (x threadIndex) unassignedDesktopThread(t thread) bool {
	if x.projectless == "" || t.Originator != "Codex Desktop" || string(t.Source) != `"vscode"` {
		return false
	}
	home := filepath.Dir(filepath.Dir(x.projectless))
	rel, err := filepath.Rel(home, t.Cwd)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return false
	}
	if path, err := filepath.Rel(x.projectless, t.Cwd); err == nil && filepath.IsLocal(path) {
		return false
	}
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(component, ".") {
			return false
		}
	}
	return true
}

// The default Desktop folder is <home>/Documents/Codex/YYYY-MM-DD/<name>.
// A missing projectId alone is not evidence of a projectless chat.
func (x threadIndex) desktopChat(cwd string) bool {
	if x.projectless == "" {
		return false
	}
	dir := filepath.Dir(cwd)
	if filepath.Dir(dir) != x.projectless {
		return false
	}
	if _, err := time.Parse(time.DateOnly, filepath.Base(dir)); err != nil {
		return false
	}
	name := filepath.Base(cwd)
	// Folder labels are host data, not ASCII slugs. The exact parent,
	// current account, local cwd and canonical directory are still checked.
	return name != "" && !strings.HasPrefix(name, ".")
}
