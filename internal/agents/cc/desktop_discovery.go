package cc

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

const desktopProjectsFile = "desktop-projects.json"

// Installation scopes are immutable. New Desktop projects have their own
// registration-local directory identities. Discovery never grants file
// access. A live native directory request requires its own decision.
type desktopDiscovery struct {
	mu             sync.RWMutex
	rows           []discoveredProject
	generalChecked bool // catalogMu, or startup before the listener is published

	// Per-session bindings live only in memory and are protected by bridge.mu.
	checkouts map[string]desktopCheckoutBinding
}

type discoveredProject struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Identity string `json:"directory"`
}

type discoveryCache struct {
	Registration string              `json:"registration"`
	Projects     []discoveredProject `json:"projects"`
}

// This projection is scoped to the local Mod only. Phones get the ordinary
// session.Project, which has a display name and an opaque project ID.
type desktopProjectPath struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func discoveryEnabled(cfg settings) bool {
	owner, ok := cfg.owner()
	return cfg.UserPlugin && cfg.DiscoverProjects && cfg.CLIPath == "" && cfg.Launch == nil &&
		ok && owner.Registered && owner.Installed
}

func (d *desktopDiscovery) projects(cfg settings) []project {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if !discoveryEnabled(cfg) || len(d.rows) == 0 {
		return cfg.Projects[:len(cfg.Projects):len(cfg.Projects)]
	}
	out := append([]project(nil), cfg.Projects...)
	for _, item := range d.rows {
		p := project{ID: item.ID, Path: item.Path}
		if item.Identity != "" && hintIdentity(p) == item.Identity && (item.ID != session.GeneralProject || generalPrivate(item.Path)) {
			out = append(out, p)
		}
	}
	return out
}

func (d *desktopDiscovery) project(id string) (project, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, item := range d.rows {
		if item.ID == id {
			p := project{ID: item.ID, Path: item.Path}
			if item.Identity != "" && hintIdentity(p) == item.Identity && (item.ID != session.GeneralProject || generalPrivate(item.Path)) {
				return p, true
			}
			break
		}
	}
	return project{}, false
}

func discoveryPath(path string) string {
	if len(path) > 4096 || !filepath.IsAbs(path) || path != filepath.Clean(path) || !visibleSource(path) ||
		strings.ContainsAny(path, "\r\n\t") {
		return ""
	}
	return hostProjectPath(path)
}

// Never enumerate a directory or read a project's settings. Only inspect the
// reported directory and its identity. Discovery confers no extra tools.
func discoveredIdentity(cfg settings, path string) string {
	if path == "" || path != discoveryPath(path) {
		return ""
	}
	owner := filepath.Dir(filepath.Dir(cfg.Socket))
	if agents.ValidateGeneralDir(path, owner) != nil {
		return ""
	}
	return hintIdentity(project{Path: path})
}

func (b *bridge) restoreDesktopProjects() {
	if !discoveryEnabled(b.cfg) {
		return
	}
	_ = withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		f, err := openSource(root, desktopProjectsFile)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !safeHint(st) {
			return errInactive
		}
		raw, err := io.ReadAll(io.LimitReader(f, maxHintBytes+1))
		var cache discoveryCache
		if err != nil || len(raw) > maxHintBytes || json.Unmarshal(raw, &cache) != nil ||
			cache.Registration != filepath.Base(b.cfg.Socket) {
			return errInactive
		}
		ids, paths, identities := map[string]bool{}, map[string]bool{}, map[string]bool{}
		for _, p := range b.cfg.Projects {
			ids[p.ID], paths[p.Path], identities[hintIdentity(p)] = true, true, true
		}
		var rows []discoveredProject
		resolver := desktopResolver{cfg: b.cfg, cache: make(map[string]desktopLocation)}
		for _, item := range cache.Projects {
			if item.ID == session.GeneralProject {
				b.discovered.generalChecked = true
				if !validAutoGeneral(b.cfg, item) {
					continue
				}
			} else if !localID.MatchString("local_" + item.ID) {
				continue
			}
			loc := resolver.resolve(item.Path)
			if ids[item.ID] || paths[item.Path] || item.Identity == "" || identities[item.Identity] ||
				item.Identity != loc.identity || item.Path != loc.root {
				continue
			}
			ids[item.ID], paths[item.Path], identities[item.Identity] = true, true, true
			rows = append(rows, item)
		}
		b.discovered.mu.Lock()
		b.discovered.rows = rows
		b.discovered.mu.Unlock()
		return nil
	})
}

// Called with catalogMu held, outside b.mu. Use the same lock as hint writes
// and disconnect so a stale listener cannot publish into a new installation.
func (b *bridge) storeDiscoveredProjects(rows []discoveredProject, general bool) (discoveredProject, error) {
	var created discoveredProject
	err := withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		if st, err := root.Lstat(desktopProjectsFile); err == nil {
			if !safeHint(st) {
				return errInactive
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		tmp := desktopProjectsFile + ".new"
		if err := removeHintFile(root, tmp); err != nil {
			return err
		}
		f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if general {
			if created = provisionGeneral(root, b.cfg, rows); created.ID != "" {
				rows = append(rows, created)
			}
		}
		raw, err := json.Marshal(discoveryCache{Registration: filepath.Base(b.cfg.Socket), Projects: rows})
		if err == nil && len(raw) > maxHintBytes {
			err = errInactive
		}
		if err == nil {
			_, err = f.Write(raw)
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = root.Remove(tmp)
			return err
		}
		return root.Rename(tmp, desktopProjectsFile)
	})
	if err != nil {
		discardEmptyGeneral(created)
	}
	return created, err
}

// Recheck the reporting engine after every unlocked filesystem operation.
// Catalog rows only identify sidebar entries. They cannot bind other engines.
func (b *bridge) discoveryReporter(v event) bool {
	if b.stopped || !localID.MatchString(v.ID) || !localID.MatchString("local_"+v.SID) ||
		v.Launch != "" || v.SID == uuid.Nil.String() {
		return false
	}
	for id, e := range b.engines {
		if time.Since(e.seen) < engineTTL && (id == v.ID) != (e.sid == v.SID) {
			return false
		}
	}
	return true
}

func (b *bridge) discoverDesktop(v event) any {
	if !discoveryEnabled(b.cfg) || !b.discoveryReporter(v) || len(v.DesktopRows) > maxDesktopRows {
		return nil
	}
	rows := v.DesktopRows
	if len(rows) == 0 { // Compatibility with a self-only Mod.
		rows = []desktopCatalogRow{{ID: v.ID, CWD: v.Path}}
	}
	if rows[0].ID != v.ID {
		return nil
	}
	// A single verified get_session(self) may report list_sessions for this
	// user registration. Resolve roots once, outside the engine/approval lock.
	// catalogMu serializes these refreshes and the subsequent index requests.
	b.mu.Unlock()
	d := &b.discovered
	d.mu.RLock()
	previous := d.rows
	d.mu.RUnlock()
	projects := d.projects(b.cfg)
	paths, identities := map[string]string{}, map[string]bool{}
	for _, p := range projects {
		if identity := hintIdentity(p); identity != "" {
			paths[p.Path] = p.ID
			identities[identity] = true
		}
	}
	resolver := desktopResolver{cfg: b.cfg, cache: make(map[string]desktopLocation)}
	locations := make(map[string]desktopLocation, len(rows))
	missing := make(map[string]desktopLocation)
	for _, row := range rows {
		if _, duplicate := locations[row.ID]; duplicate {
			locations[row.ID] = desktopLocation{}
			delete(missing, row.ID)
			continue
		}
		loc := resolver.location(row)
		if loc.path == "" && row.ID != v.ID {
			if root := resolver.missingCheckout(row); root != "" {
				missing[row.ID] = desktopLocation{path: discoveryPath(row.CWD), root: root}
			}
		}
		if loc.path != loc.root {
			owner := resolver.resolve(loc.root)
			if owner.identity == "" || owner.path != loc.root || owner.root != loc.root {
				loc = desktopLocation{}
			}
		}
		locations[row.ID] = loc
	}
	workspace := resolver.workspace(v, locations[v.ID])
	b.mu.Lock()
	if workspace.path == "" || !b.discoveryReporter(v) {
		return nil
	}
	bindings := make(map[string]string, len(rows))
	var added []discoveredProject
	for _, row := range rows {
		loc := locations[row.ID]
		if loc.root == "" {
			continue
		}
		id := paths[loc.root]
		if row.ID == v.ID && v.Project != "" && v.Project != id || !b.matchesDesktopLocation(row.ID, id, loc) {
			continue
		}
		if id == "" {
			identity := resolver.cache[loc.root].identity
			if identity == "" || identities[identity] {
				continue
			}
			id = uuid.NewString()
			paths[loc.root], identities[identity] = id, true
			projects = append(projects, project{ID: id, Path: loc.root})
			added = append(added, discoveredProject{ID: id, Path: loc.root, Identity: identity})
		}
		bindings[row.ID] = id
	}
	if bindings[v.ID] == "" || !b.canBindWorkspace(v, workspace) {
		return nil
	}
	general := !d.generalChecked && autoGeneral(b.cfg)
	if len(added) > 0 || general {
		b.mu.Unlock()
		next := make([]discoveredProject, 0, len(previous)+len(added))
		for _, old := range previous {
			if paths[old.Path] == old.ID {
				next = append(next, old)
			}
		}
		next = append(next, added...)
		created, err := b.storeDiscoveredProjects(next, general)
		b.mu.Lock()
		if err != nil {
			return nil
		}
		if !b.discoveryReporter(v) || !b.matchesDesktopLocation(v.ID, bindings[v.ID], locations[v.ID]) || !b.canBindWorkspace(v, workspace) {
			b.mu.Unlock()
			_, _ = b.storeDiscoveredProjects(previous, false)
			discardEmptyGeneral(created)
			b.mu.Lock()
			return nil
		}
		if general {
			d.generalChecked = true
		}
		if created.ID != "" {
			next = append(next, created)
			projects = append(projects, project{ID: created.ID, Path: created.Path})
		}
		d.mu.Lock()
		d.rows = next
		d.mu.Unlock()
		for id := range b.parents {
			if _, ok := b.project(id); !ok {
				delete(b.parents, id)
			}
		}
	}
	if d.checkouts == nil {
		d.checkouts = make(map[string]desktopCheckoutBinding)
	}
	for id, p := range bindings {
		loc := locations[id]
		if loc.path == loc.root && !(id == v.ID && workspace.path != loc.path) {
			continue
		}
		co := d.checkouts[id]
		if co.project == "" {
			if len(d.checkouts) >= maxDesktopIndex {
				if id == v.ID {
					return nil
				}
				delete(bindings, id)
				continue
			}
			co = desktopCheckoutBinding{desktopLocation: loc, project: p}
		}
		if id == v.ID {
			co.awaiting = false
			co.sid = v.SID
			co.desktopLocation = workspace
			co.listed, co.pid = desktopLocation{}, 0
			if workspace != loc {
				co.listed, co.pid = loc, v.peerPID
			}
		}
		d.checkouts[id] = co
	}
	// Resolve these last. A valid sibling may have just introduced the repo.
	// Missing worktrees cannot register a project or bind an engine.
	for id, lost := range missing {
		if p := paths[lost.root]; b.retainMissingCheckout(id, p, lost.path) {
			bindings[id] = p
		}
	}
	list := make([]desktopProjectPath, 0, len(projects))
	for _, p := range projects {
		list = append(list, desktopProjectPath{p.ID, p.Path})
	}
	result := map[string]any{"projects": list}
	if len(v.DesktopRows) != 0 {
		result["bindings"] = bindings
	}
	return result
}
