package cc

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

// Scope-bearing approvals are a separate, explicit Desktop registration.
// Discovery can add a session to the index, never to this list.
func (s settings) hasApprovalScopes() bool {
	return s.DynamicDirectories || s.SessionReadRoot != "" || s.SessionWriteRoot != "" || s.WebFetchApprovals ||
		s.SessionApprovals || s.PersistentApprovals || s.OutsideSandbox
}

func (s settings) scopeProject(id string) *project {
	if id != "" && id != session.GeneralProject && s.UserPlugin && s.Launch == nil {
		for i := range s.Projects {
			p := &s.Projects[i]
			if p.ID == id && p.ScopeIdentity != "" {
				return p
			}
		}
	}
	return nil
}

func scopePath(path string) bool {
	if !approval.ValidSessionDirectory(path) || !visibleSource(path) ||
		strings.ContainsAny(path, "*?[]{}()!#$") {
		return false
	}
	switch strings.ToLower(path) {
	case "/private/tmp", "/private/var", "/private/var/folders", "/users/shared", "/usr/local":
		return false
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, "/private/"), "/") {
		if sensitiveSource.MatchString(part) || sensitiveName.MatchString(part) {
			return false
		}
		switch strings.ToLower(part) {
		case "keychains", "library", "system", "applications", "etc", "ssh", "gnupg":
			return false
		}
	}
	return true
}

func scopeRootID(path, home string) string {
	if !scopePath(path) {
		return ""
	}
	return editRootID(path, home)
}

func (a *Adapter) prepareApprovalScopes(cfg *settings) error {
	cfg.DynamicDirectories = a.DynamicDirectories && cfg.UserPlugin && cfg.Launch == nil
	cfg.SessionReadRoot, cfg.SessionWriteRoot = a.SessionReadRoot, a.SessionWriteRoot
	cfg.SessionApprovals, cfg.PersistentApprovals = a.SessionApprovals, a.PersistentApprovals
	cfg.WebFetchApprovals, cfg.OutsideSandbox = a.WebFetchApprovals, a.OutsideSandbox
	if !cfg.hasApprovalScopes() {
		return nil
	}
	if !cfg.UserPlugin || len(a.Projects) == 0 && !(cfg.DynamicDirectories && cfg.DiscoverProjects) {
		return errors.New("CC scoped approvals require --user-plugin and an explicit --project")
	}
	if (cfg.SessionApprovals || cfg.OutsideSandbox || cfg.PersistentApprovals && !cfg.WebFetchApprovals) && cfg.CommandRoot == "" {
		return errors.New("CC command approvals require --command-root")
	}
	if cfg.SessionWriteRoot != "" && cfg.WriteRoot == "" && cfg.EditRoot == "" {
		return errors.New("CC --session-write-root requires --write-root or --edit-root")
	}
	for _, pair := range []struct {
		root, identity *string
		flag           string
	}{
		{&cfg.SessionReadRoot, &cfg.SessionReadIdentity, "--session-read-root"},
		{&cfg.SessionWriteRoot, &cfg.SessionWriteIdentity, "--session-write-root"},
	} {
		if *pair.root == "" {
			continue
		}
		path := hostInstallPath(*pair.root)
		id := scopeRootID(path, a.Home)
		if id == "" {
			return errors.New("CC " + pair.flag + " requires a dedicated, non-sensitive directory without links or rule metacharacters")
		}
		*pair.root, *pair.identity = path, id
	}
	for i := range cfg.Projects {
		p := &cfg.Projects[i]
		if p.ID != session.GeneralProject {
			if cfg.DynamicDirectories {
				p.ScopeIdentity = hintIdentity(*p)
			} else {
				p.ScopeIdentity = scopeRootID(p.Path, a.Home)
			}
		}
	}
	if !cfg.validApprovalScopes(a.Home) {
		return errors.New("CC scoped approvals need distinct, verifiable project and directory boundaries")
	}
	return nil
}

func (s settings) validApprovalScopes(home string) bool {
	// A discovery-only installation registers the plugin before Desktop
	// reports its first project. It can observe live file requests, but
	// has no project to which a fixed rule could be bound.
	if s.Registration != nil {
		return s.UserPlugin && s.DynamicDirectories && s.DiscoverProjects &&
			s.Launch == nil && s.CLIPath == "" && len(s.Projects) == 0 &&
			s.SessionReadRoot == "" && s.SessionWriteRoot == "" && s.SessionReadIdentity == "" && s.SessionWriteIdentity == "" &&
			!s.WebFetchApprovals && !s.SessionApprovals && !s.PersistentApprovals && !s.OutsideSandbox &&
			s.WriteRoot == "" && s.CommandRoot == "" && s.EditRoot == ""
	}
	if !s.UserPlugin || s.Launch != nil || s.CLIPath != "" ||
		s.SessionWriteRoot != "" && s.WriteRoot == "" && s.EditRoot == "" ||
		s.CommandRoot == "" && (s.SessionApprovals || s.OutsideSandbox || s.PersistentApprovals && !s.WebFetchApprovals) {
		return false
	}
	selected := false
	for _, p := range s.Projects {
		if p.ID == session.GeneralProject {
			continue
		}
		id := hintIdentity(p)
		if !s.DynamicDirectories {
			id = scopeRootID(p.Path, home)
		}
		if p.ScopeIdentity == "" || p.ScopeIdentity != id {
			return false
		}
		selected = true
	}
	if !selected && !(s.DynamicDirectories && s.DiscoverProjects) {
		return false
	}
	for i, pair := range [][2]string{{s.SessionReadRoot, s.SessionReadIdentity}, {s.SessionWriteRoot, s.SessionWriteIdentity}} {
		root, id := pair[0], pair[1]
		if root == "" && id == "" {
			continue
		}
		if id == "" || scopeRootID(root, home) != id {
			return false
		}
		// At least one caller must be able to ask for this exact root. In
		// particular a root inside another selected project is not a way
		// to give the source project access to that project's files.
		eligible := false
		for _, p := range s.Projects {
			if p.ID != session.GeneralProject && (i == 0 || p.Path == s.WriteRoot || p.Path == s.EditRoot) && directoryAllowed(s.Projects, p.ID, root) {
				eligible = true
				break
			}
		}
		if !eligible {
			return false
		}
	}
	return true
}

// Use directory identities as well as names so that case aliases on a
// case-insensitive volume do not turn one project into another.
func underDirectory(base, child string) bool {
	dir, err := os.Stat(base)
	if err != nil {
		return true
	}
	for {
		st, err := os.Stat(child)
		if err != nil || os.SameFile(dir, st) {
			return true
		}
		parent := filepath.Dir(child)
		if parent == child {
			return false
		}
		child = parent
	}
}

func directoryAllowed(projects []project, projectID, root string) bool {
	for _, p := range projects {
		if p.ID != projectID && (underDirectory(root, p.Path) || underDirectory(p.Path, root)) {
			return false
		}
		if p.ID == projectID && p.Path != root && underDirectory(root, p.Path) {
			return false
		}
	}
	return true
}

// The hook receives a fixed, canonical tool restriction as an argv value.
// It never loads a user profile or reads a project's settings. The daemon
// independently computes the same restriction before exposing a choice.
type hookScope struct {
	Dynamic                      bool `json:",omitempty"`
	Tool                         string
	Directory                    string
	Session, Persistent, Outside bool
}

func (p hookScope) encode() string {
	if p == (hookScope{}) {
		return ""
	}
	data, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(data)
}
func parseHookScope(raw string) (hookScope, bool) {
	if len(raw) > 4096 {
		return hookScope{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	var p hookScope
	if err != nil || json.Unmarshal(data, &p) != nil || p.Tool == "" || p.encode() != raw {
		return hookScope{}, false
	}
	if p.Dynamic {
		return p, (p.Tool == "Read" || p.Tool == "Write" || p.Tool == "Edit") && p.Directory == "" && !p.Session && !p.Persistent && !p.Outside
	}
	switch p.Tool {
	case "Write", "Edit", "Read":
		return p, scopePath(p.Directory) && !p.Session && !p.Persistent && !p.Outside
	case "WebFetch":
		return p, p.Directory == "" && !p.Session && !p.Outside
	case "Bash":
		return p, p.Directory == "" && (p.Session || p.Persistent || p.Outside)
	}
	return hookScope{}, false
}

func (s settings) hookScope(tool string) hookScope {
	if s.dynamicDirectory(tool) {
		return hookScope{Tool: tool, Dynamic: true}
	}
	switch tool {
	case "Bash":
		if s.SessionApprovals || s.PersistentApprovals || s.OutsideSandbox {
			return hookScope{Tool: tool, Session: s.SessionApprovals, Persistent: s.PersistentApprovals, Outside: s.OutsideSandbox}
		}
	case "Write", "Edit":
		if s.SessionWriteRoot != "" {
			return hookScope{Tool: tool, Directory: s.SessionWriteRoot}
		}
	case "Read":
		if s.SessionReadRoot != "" {
			return hookScope{Tool: tool, Directory: s.SessionReadRoot}
		}
	case "WebFetch":
		if s.WebFetchApprovals {
			return hookScope{Tool: tool, Persistent: s.PersistentApprovals}
		}
	}
	return hookScope{}
}

type approvalHookTarget struct{ tool, root, scope string }

// The fixed Read and WebFetch policies are shared by all selected projects.
// Keep the pre-IPC cwd filter in one argv entry of fixed-size digests.
// The bridge still checks the real
// project identity and scope independently. This list grants no permissions.
const selectedProjects = "@projects:"

func selectedHookRoots(projects []project) string {
	var ids []byte
	var last string
	for _, p := range projects {
		if p.ID == session.GeneralProject || p.Path == "" {
			continue
		}
		last = p.Path
		id := sha256.Sum256([]byte(last))
		ids = append(ids, id[:]...)
	}
	if len(ids) <= sha256.Size {
		return last // retain the existing single-project argv form
	}
	return selectedProjects + base64.RawURLEncoding.EncodeToString(ids)
}

func matchesHookProject(root, cwd string) bool {
	encoded, ok := strings.CutPrefix(root, selectedProjects)
	if !ok || cwd == "" {
		return false
	}
	ids, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(ids) < 2*sha256.Size || len(ids)%sha256.Size != 0 ||
		base64.RawURLEncoding.EncodeToString(ids) != encoded {
		return false
	}
	id := sha256.Sum256([]byte(cwd))
	for len(ids) > 0 {
		if bytes.Equal(ids[:sha256.Size], id[:]) {
			return true
		}
		ids = ids[sha256.Size:]
	}
	return false
}

func (s settings) approvalHookTargets() []approvalHookTarget {
	var targets []approvalHookTarget
	add := func(tool, root string) {
		if root != "" {
			targets = append(targets, approvalHookTarget{tool, root, s.hookScope(tool).encode()})
		}
	}
	if s.dynamicDirectory("Write") {
		add("Write", liveProject)
		add("Edit", liveProject)
	} else {
		add("Write", s.WriteRoot)
		add("Edit", s.EditRoot)
	}
	if s.dynamicDirectory("Read") {
		add("Read", liveProject)
	}
	add("Bash", s.CommandRoot)
	if s.SessionReadRoot != "" || s.WebFetchApprovals {
		root := selectedHookRoots(s.Projects)
		if s.SessionReadRoot != "" {
			add("Read", root)
		}
		if s.WebFetchApprovals {
			add("WebFetch", root)
		}
	}
	return targets
}
