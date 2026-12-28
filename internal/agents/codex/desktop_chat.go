package codex

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

// Recognize Desktop's default projectless location only for the local
// profile. A custom server profile or an explicit --general-dir must never
// silently select the daemon's Documents folder.
func (c *client) desktopChatRoot() string {
	if !c.cfg.DiscoverProjects || len(c.cfg.Projects) != 0 {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) || filepath.Clean(home) != home ||
		filepath.Dir(home) == home || c.serverHome != filepath.Join(home, ".codex") {
		return ""
	}
	return filepath.Join(home, "Documents", "Codex")
}

// The picker may offer a new ordinary conversation, not the authority to
// work in the parent directory. This check is side-effect free on refresh.
func (c *client) newChatDirectory(scope []project) string {
	root := c.desktopChatRoot()
	if root == "" || !c.cfg.Create {
		return ""
	}
	parent := filepath.Join(root, time.Now().Format(time.DateOnly))
	for _, p := range scope {
		if p.general() || p.Dir != "" && underProject(p, parent) {
			return ""
		}
	}
	for _, name := range []string{filepath.Dir(root), root, parent} {
		info, err := os.Lstat(name)
		if os.IsNotExist(err) {
			break
		}
		if err != nil || !info.IsDir() {
			return ""
		}
	}
	return parent
}

func (c *client) startProject(ctx context.Context, scope []project, id string) (project, error) {
	p, ok := (settings{Projects: scope}).byID(id)
	if !ok && id == session.GeneralProject {
		return c.claimDesktopChat(ctx, scope)
	}
	if !ok || !p.creatable() || !p.valid() {
		return project{}, errUnavailable
	}
	if !c.cfg.DiscoverProjects || p.general() {
		native, err := c.lookup(ctx, p.Dir)
		if err != nil || native.ID != p.Native {
			return project{}, errUnavailable
		}
	}
	return p, nil
}

// Only the first explicit send can allocate a workspace. Have App Server
// claim a fresh directory without following symlinks; never use prompt
// text for a directory name or reuse an earlier chat. No retry on failure.
func (c *client) claimDesktopChat(ctx context.Context, scope []project) (project, error) {
	parent := c.newChatDirectory(scope)
	if parent == "" {
		return project{}, errUnavailable
	}
	dir := filepath.Join(parent, "new-chat-"+uuid.NewString())
	var made struct {
		Path                  string
		SubdirectoriesCreated bool
	}
	params := object{"path": dir, "subdirectories": []string{"outputs", "work"}}
	if err := c.call(ctx, "fs/createUniqueDirectory", params, &made); err != nil || made.Path != dir || !made.SubdirectoriesCreated {
		return project{}, errUnavailable
	}
	p := project{ID: session.GeneralProject, Name: "普通对话", Dir: dir, detached: true}
	if !p.valid() {
		return project{}, errUnavailable
	}
	// The claim may have made a formerly absent project root available.
	// Do not post into a directory now owned by a named project.
	current, err := c.projectScope(ctx)
	if err != nil || c.newChatDirectory(current) != parent {
		return project{}, errUnavailable
	}
	for _, owner := range current {
		if owner.Dir == dir {
			return project{}, errUnavailable
		}
	}
	return p, nil
}
