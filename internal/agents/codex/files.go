package codex

import (
	"context"
	"path/filepath"
	"strings"
)

// Resolve the settings of this specific thread. A parent process having
// filesystem access is not evidence for a custom or external sandbox.
func (c *client) MayReadFile(ctx context.Context, sid, path string) bool {
	id := nativeID(sid)
	if id == "" {
		return false
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return false
	}
	defer unlock()
	return c.mayReadBoundFile(ctx, id, path)
}

// Caller holds the per-session lock. Do not reacquire it when history
// needs to check a structured local image against the same host policy.
func (c *client) mayReadBoundFile(ctx context.Context, id, path string) bool {
	settings, err := c.readSettings(ctx, id, false)
	if err != nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.states[id]
	k := settings.key
	if s == nil || s.policy.revision != settings.permissions.Revision || k.modified {
		return false
	}
	if s.project.detached {
		// Desktop assigns its own cwd to ordinary chats. Their visualizations
		// belong to this exact chat, even without a registered project root.
		return chatVisualization(s.project, id, path, k)
	}
	// The approval cadence is independent of the filesystem profile.
	// Desktop can use its built-in full access sandbox with on-request approvals.
	if k.matchesProfile(fullProfile) {
		return true
	}
	if !(k.matchesProfile(workspaceProfile) || k.matchesProfile(readOnlyProfile)) {
		return false
	}
	if k.writeRoot != "" && filepath.Dir(path) == k.writeRoot && filepath.Base(k.writeRoot) == id && strings.HasSuffix(path, ".html") {
		return true
	}
	rel, err := filepath.Rel(s.project.Dir, path)
	return err == nil && filepath.IsLocal(rel) && s.project.valid()
}

func chatVisualization(p project, id, path string, k permissionKey) bool {
	if !p.valid() || filepath.Clean(path) != path || !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".html") ||
		k.modified || !(k.matchesProfile(fullProfile) || k.matchesProfile(workspaceProfile) || k.matchesProfile(readOnlyProfile)) {
		return false
	}
	parent := filepath.Dir(path)
	return parent == filepath.Join(p.Dir, "visualizations") ||
		(k.writeRoot != "" && parent == k.writeRoot && filepath.Base(parent) == id)
}
