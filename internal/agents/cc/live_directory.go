package cc

import (
	"path/filepath"
	"strconv"
	"strings"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

// A user-level hook can receive a new path from Desktop itself. The
// authenticated live session, its project and its native call are still
// checked independently by the Mod, hook and bridge.
const liveProject = "@desktop"

func (s settings) dynamicDirectory(tool string) bool {
	if !s.DynamicDirectories || !s.UserPlugin || s.Launch != nil {
		return false
	}
	switch tool {
	case "Read":
		return s.SessionReadRoot == ""
	case "Write", "Edit":
		return s.SessionWriteRoot == ""
	}
	return false
}

func (b *bridge) boundProject(id string) *project {
	if id == session.GeneralProject {
		return nil
	}
	if p := b.cfg.scopeProject(id); p != nil {
		return p
	}
	if !b.cfg.DynamicDirectories || !b.cfg.DiscoverProjects {
		return nil
	}
	p, ok := b.discovered.project(id)
	if !ok {
		return nil
	}
	p.ScopeIdentity = hintIdentity(p)
	if p.ScopeIdentity == "" {
		return nil
	}
	return &p
}

func (s hookScope) forFile(path string) hookScope {
	if s.Dynamic {
		s.Directory = filepath.Dir(path)
	}
	return s
}

func (s hookScope) matchesFile(path string) bool {
	if s.Directory == "" || filepath.Dir(path) != s.Directory {
		return false
	}
	if !s.Dynamic {
		return scopePath(s.Directory) && scopeLeaf(path)
	}
	// CC uses a glob expression for a subtree. A literal target cannot
	// contain rule syntax or normalize to a different file.
	return literalSubtree(s.Directory) && discoveryPath(path) == path &&
		len(path) <= 1024 && strings.TrimSpace(filepath.Base(path)) == filepath.Base(path)
}

func literalSubtree(root string) bool {
	return approval.ValidSessionDirectory(root) && !strings.ContainsAny(root, "*?[]{}()!#$")
}

// The native callback uses a single choice string for its one-shot
// receipt. An ancestor is encoded only as a number of parent steps.
func directoryChoice(choice string) (string, int) {
	const tag = "directory_session:"
	if !strings.HasPrefix(choice, tag) {
		return choice, 0
	}
	n, err := strconv.ParseUint(choice[len(tag):], 10, 16)
	if err != nil || n == 0 || strconv.FormatUint(n, 10) != choice[len(tag):] {
		return "", 0
	}
	return "directory_session", int(n)
}

func (p nativeProposal) selectedRule(choice, path, content string) (string, string) {
	tool, inner := p.rule(path, content)
	_, levels := directoryChoice(choice)
	if levels == 0 {
		return tool, inner
	}
	if !p.Scope.Dynamic || p.Offer != "directory" || tool != "Read" && tool != "Edit" {
		return "", ""
	}
	dir := p.Scope.Directory
	for i := 0; i < levels; i++ {
		dir = filepath.Dir(dir)
		if !literalSubtree(dir) {
			return "", ""
		}
	}
	return tool, "/" + dir + "/**"
}
