package agy

import (
	"context"
	"path/filepath"
	"tapit/protocol"
)

// Re-use the bound, current workspace and AGY's explicit user-facing
// delivery metadata. A reference in prose cannot grant a different root.
func (c *Client) MayReadFile(ctx context.Context, sid, path string) bool {
	if !c.allowed(sid) {
		return false
	}
	if filepath.Base(filepath.Dir(path)) == sid {
		r, err := c.call(ctx, "artifact.check", map[string]string{"session_id": sid, "path": path})
		if err == nil && r.Data.ArtifactVisible {
			return true
		}
	}
	if !c.ReadChanges || c.sessionID != "projects" {
		return false
	}
	w, err := c.workspace(ctx, protocol.ChangesRead{SessionID: sid, Scope: "workspace"})
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(w.Root, path)
	return err == nil && filepath.IsLocal(rel)
}
