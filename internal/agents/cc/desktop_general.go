package cc

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"tapit/protocol/session"
)

// Claude Desktop gives chats created without a project their own temporary
// roots. These remain independent identities for opening and managing chats.
// Only automatically discovered Desktop paths qualify. Never infer this
// from a display name, and never adopt a scratch root as the general target.
var scratchFolder = regexp.MustCompile(`^scratch-[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{6}$`)

func (b *bridge) desktopScratch(p project) bool {
	if !scratchFolder.MatchString(filepath.Base(p.Path)) || !discoveryEnabled(b.cfg) ||
		p.ID == session.GeneralProject || slices.ContainsFunc(b.cfg.Projects, func(named project) bool { return named.ID == p.ID || named.Path == p.Path }) {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return false
	}
	// The App and the provider-specific App keep two UUID namespaces
	// between scratch-workspaces and the per-conversation directory.
	parent := filepath.Dir(p.Path)
	for range 2 {
		if !localID.MatchString("local_" + strings.ToLower(filepath.Base(parent))) {
			return false
		}
		parent = filepath.Dir(parent)
	}
	support := filepath.Join(home, "Library", "Application Support")
	return parent == filepath.Join(support, "Claude", "scratch-workspaces") ||
		parent == filepath.Join(support, "Claude-3p", "scratch-workspaces")
}

func (b *bridge) creationTarget(id string) (project, bool) {
	p, ok := b.project(id)
	return p, ok && !b.desktopScratch(p)
}

// Auto-provision only for an installed user Mod with BOTH discovery and
// native creation. Keep the install journal and all tool scopes immutable.
func autoGeneral(cfg settings) bool {
	if !discoveryEnabled(cfg) || !cfg.Create {
		return false
	}
	for _, p := range cfg.Projects {
		if p.ID == session.GeneralProject {
			return false
		}
	}
	return true
}

func generalPaths(cfg settings) (string, string) {
	owner, ok := cfg.owner()
	if !ok || !marketName.MatchString(owner.Market) {
		return "", ""
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil || discoveryPath(home) == "" || filepath.Dir(home) == home {
		return "", ""
	}
	primary := filepath.Join(home, "Documents", "Tapit", "Claude")
	return primary, primary + "-" + strings.TrimPrefix(owner.Market, "tapit-cc-")
}

func generalPrivate(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && pendingOwner(st) && st.Mode().Perm() == 0700
}

func validAutoGeneral(cfg settings, p discoveredProject) bool {
	first, fallback := generalPaths(cfg)
	return autoGeneral(cfg) && first != "" && (p.Path == first || p.Path == fallback) &&
		generalPrivate(p.Path) && p.Identity != "" && discoveredIdentity(cfg, p.Path) == p.Identity
}

// A failed cache write may remove only the exact, still-empty folder we made.
func discardEmptyGeneral(item discoveredProject) {
	if item.ID == session.GeneralProject && item.Identity != "" && hintIdentity(project{Path: item.Path}) == item.Identity {
		_ = os.Remove(item.Path)
	}
}

// Check the existing parent before creating each component. Even an
// intermediate Tapit folder must not be added to an authorized project.
func generalParentAvailable(path string, cfg settings, rows []discoveredProject) bool {
	for _, p := range cfg.Projects {
		if underDirectory(p.Path, path) {
			return false
		}
	}
	for _, p := range rows {
		if underDirectory(p.Path, path) {
			return false
		}
	}
	for _, base := range []string{filepath.Dir(filepath.Dir(cfg.Socket)), cfg.SessionReadRoot, cfg.SessionWriteRoot} {
		if base != "" && underDirectory(base, path) {
			return false
		}
	}
	return true
}

// Called under the private registration lock. Re-read the opt-ins before
// creating anything, including for legacy installations without hook scopes.
func provisionGeneral(root *os.Root, cfg settings, rows []discoveredProject) discoveredProject {
	var none discoveredProject
	f, err := openSource(root, "enabled")
	if err != nil {
		return none
	}
	defer f.Close()
	var live settings
	if json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&live) != nil || !reflect.DeepEqual(live, cfg) || !autoGeneral(live) {
		return none
	}
	first, fallback := generalPaths(cfg)
	if first == "" {
		return none
	}
	parent := filepath.Dir(first)
	for _, path := range []string{filepath.Dir(parent), parent} {
		if !generalParentAvailable(filepath.Dir(path), cfg, rows) {
			return none
		}
		if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
			return none
		}
		st, err := os.Lstat(path)
		if err != nil || !st.IsDir() || !pendingOwner(st) || hintIdentity(project{Path: path}) == "" {
			return none
		}
	}
	if !generalParentAvailable(parent, cfg, rows) {
		return none
	}
	dir, err := os.OpenRoot(parent)
	if err != nil {
		return none
	}
	defer dir.Close()
	// Never adopt an existing folder, even an empty one. A registration-local
	// fallback leaves an unrelated Documents/Tapit/Claude untouched.
	for _, path := range []string{first, fallback} {
		name := filepath.Base(path)
		if err := dir.Mkdir(name, 0700); os.IsExist(err) {
			continue
		} else if err != nil {
			return none
		}
		st, err := dir.Lstat(name)
		if err != nil || !st.IsDir() {
			return none
		}
		item := discoveredProject{ID: session.GeneralProject, Path: path, Identity: fileID(st)}
		if !validAutoGeneral(live, item) {
			discardEmptyGeneral(item)
			return none
		}
		return item
	}
	return none
}
