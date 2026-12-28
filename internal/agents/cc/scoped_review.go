package cc

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"tapit/internal/agents"
	"tapit/protocol/approval"
)

// The native host writes localSettings. Inspect only link/identity metadata,
// never the settings contents. Replacing the destination invalidates the card.
func localRuleTarget(root string) (string, bool) {
	dir := filepath.Join(root, ".claude")
	st, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return "absent", true
	}
	if err != nil || !st.IsDir() || !pendingOwner(st) || fileID(st) == "" {
		return "", false
	}
	id := fileID(st)
	f, err := os.Lstat(filepath.Join(dir, "settings.local.json"))
	if os.IsNotExist(err) {
		return id, true
	}
	if err != nil || !f.Mode().IsRegular() || !singleLink(f) || !pendingOwner(f) || fileID(f) == "" {
		return "", false
	}
	return fmt.Sprintf("%s:%s:%d:%d", id, fileID(f), f.Size(), f.ModTime().UnixNano()), true
}

func (b *bridge) scopeDirectoryValid(projectID, root string, read bool) bool {
	path, id := b.cfg.SessionWriteRoot, b.cfg.SessionWriteIdentity
	if read {
		path, id = b.cfg.SessionReadRoot, b.cfg.SessionReadIdentity
	}
	return path == root && id != "" && id == hintIdentity(project{Path: root}) && directoryAllowed(b.discovered.projects(b.cfg), projectID, root)
}

func (b *bridge) scopedReview(projectID, path, old, content string, p nativeProposal) reviewTarget {
	var none reviewTarget
	proj := b.boundProject(projectID)
	if proj == nil || p.Scope.Tool == "" || p.Scope != b.cfg.hookScope(p.Scope.Tool).forFile(path) ||
		hintIdentity(*proj) != proj.ScopeIdentity || (p.Outside && !p.Scope.Outside) {
		return none
	}
	if p.Scope.Tool != "Edit" && old != "" {
		return none
	}
	var target reviewTarget
	switch p.Scope.Tool {
	case "Bash":
		target = b.reviewInput(projectID, path, content, true, true)
	case "WebFetch":
		if _, _, ok := webTarget(path); !ok || !visibleSource(content) || strings.TrimSpace(content) == "" {
			return none
		}
		dir, e := os.Lstat(proj.Path)
		if e != nil || !dir.IsDir() || fileID(dir) != proj.ScopeIdentity {
			return none
		}
		target = reviewTarget{dir: dir, op: "web_fetch"}
	case "Read", "Write", "Edit":
		if !p.Scope.Dynamic && (p.Scope.Tool == "Write" && proj.Path != b.cfg.WriteRoot ||
			p.Scope.Tool == "Edit" && proj.Path != b.cfg.EditRoot) {
			return none
		}
		if _, offered := p.permissionUpdate("directory_session", path, content); !offered {
			// A missing directory proposal cannot put a file in another
			// directory on a single-file card.
			if p.Scope.Tool == "Edit" {
				return b.reviewEdit(projectID, path, old, content)
			}
			if p.Scope.Tool == "Write" {
				return b.review(projectID, path, content, false)
			}
			return none
		}
		root := p.Scope.Directory
		if !p.Scope.Dynamic && !b.scopeDirectoryValid(projectID, root, p.Scope.Tool == "Read") ||
			path != filepath.Join(root, filepath.Base(path)) {
			return none
		}
		id := b.cfg.SessionWriteIdentity
		if p.Scope.Tool == "Read" {
			id = b.cfg.SessionReadIdentity
		}
		if p.Scope.Dynamic {
			id = hintIdentity(project{Path: root})
			if id == "" || !p.Scope.matchesFile(path) {
				return none
			}
		}
		if p.Scope.Tool == "Edit" {
			return reviewEditAt(root, id, path, old, content, true)
		}
		dir, e := os.Lstat(root)
		if e != nil || !dir.IsDir() {
			return none
		}
		if p.Scope.Tool == "Write" {
			if fileID(dir) != id {
				return none
			}
			target = reviewWriteFile(root, path, dir, p.Scope.Dynamic)
			if target.file != nil && target.file.Mode().Perm()&0111 != 0 {
				return none
			}
			return target
		}
		f, e := os.Lstat(path)
		if fileID(dir) != id || content != "" || e != nil || !f.Mode().IsRegular() ||
			!singleLink(f) || f.Mode().Perm()&0111 != 0 {
			return none
		}
		return reviewTarget{op: "read", dir: dir, file: f}
	default:
		return none
	}
	if _, ok := p.permissionUpdate("persistent", path, content); ok {
		var safe bool
		target.policy, safe = localRuleTarget(proj.Path)
		if !safe {
			return none
		}
	}
	return target
}

func (a *challenge) reviewDetails(content string) (*approval.Details, bool) {
	p := a.nativeScope
	d := approval.Details{Operation: a.target.op, Content: content, Negative: "decline"}
	switch d.Operation {
	case "command":
		d.TargetKind, d.Target = "project", filepath.Base(a.path)
		d.OutsideSandbox = p.Outside
		if u, ok := p.permissionUpdate("session", a.path, a.content); ok {
			d.AllowSession, d.SessionRule = true, u.rule()
		}
	case "web_fetch":
		scheme, host, ok := webTarget(a.path)
		if !ok {
			return nil, false
		}
		d.TargetKind, d.Target, d.NetworkProtocol, d.Content = "host", host, scheme, ""
	case "create", "overwrite", "replace", "read":
		d.TargetKind, d.Target = "file", filepath.Base(a.path)
		if _, ok := p.permissionUpdate("directory_session", a.path, a.content); ok {
			d.DirectoryAccess = "write"
			if d.Operation == "read" {
				d.DirectoryAccess = "read"
			}
			d.TargetKind, d.Target, d.SessionDirectory = "file", a.path, p.Scope.Directory
		}
	default:
		return nil, false
	}
	if u, ok := p.permissionUpdate("persistent", a.path, a.content); ok {
		d.PersistentRule, d.PersistentScope = u.rule(), "project"
	}
	if !d.Scoped() {
		return &d, d.Valid()
	}
	return &d, agents.ApprovalScopeMatches("cc", d)
}

func (a *challenge) offers(choice string) bool {
	if choice == "once" || choice == "deny" {
		return true
	}
	d := a.req.Details
	if a.nativeBinding == "" || !a.req.HostManaged || d == nil || !agents.ApprovalScopeMatches("cc", *d) || a.recovery == nil {
		return false
	}
	u, ok := a.nativeScope.permissionUpdate(choice, a.path, a.content)
	if !ok {
		return false
	}
	action, _ := directoryChoice(choice)
	switch action {
	case "session":
		return d.AllowSession && d.SessionRule == u.rule()
	case "persistent":
		return d.PersistentRule == u.rule() && d.PersistentScope == "project"
	case "directory_session":
		return d.SessionDirectory == a.nativeScope.Scope.Directory && d.Target == a.path &&
			(d.DirectoryAccess == "read" && u.tool == "Read" || d.DirectoryAccess == "write" && u.tool == "Edit")
	}
	return false
}
