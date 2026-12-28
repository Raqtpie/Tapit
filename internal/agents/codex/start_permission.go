package codex

import (
	"context"
	"slices"
)

func (c *client) startProfiles(ctx context.Context, dir string) profileAccess {
	if !c.cfg.Create || !c.cfg.PermissionSwitch || dir == "" {
		return profileAccess{}
	}
	p := c.allowedProfiles(ctx, dir)
	p.full = p.full && c.cfg.FullAccess
	return p
}

func (p profileAccess) startChoices() []string {
	if !p.readOnly && !p.workspace {
		return nil
	}
	var out []string
	if p.user {
		out = append(out, "on-request")
	}
	if p.auto {
		out = append(out, "approve-for-me")
	}
	// A new full-access thread has no prior profile to restore. As with
	// reconnecting a thread, require a supported read-only exit.
	if p.canEnter(readOnlyProfile) {
		out = append(out, "full-access")
	}
	return out
}

// With a reviewer selection leave the host's sandbox in place. Never
// implicitly change a read-only default into a writable workspace.
func setStartMode(params object, mode string) {
	params["approvalPolicy"], params["approvalsReviewer"] = "on-request", "user"
	if mode == "approve-for-me" {
		params["approvalsReviewer"] = "auto_review"
	}
	if mode == "full-access" {
		params["permissions"], params["approvalPolicy"] = fullProfile, "never"
	}
}

// An unmaterialized thread cannot be resumed. The authoritative thread/start
// response is the only readback available before submitting the first input.
func (p profileAccess) verifiedStart(home string, t thread, mode string, n nativePermissions, roots []string) *permissionKey {
	k := n.key()
	if n.Cwd != t.Cwd || t.Status.Type != "idle" || len(t.Status.ActiveFlags) != 0 || k.mode != mode || k.network || k.modified ||
		!slices.Contains(p.startChoices(), mode) {
		return nil
	}
	if _, ok := settingsRoots(home, t, roots, k); !ok {
		return nil
	}
	if mode == "full-access" {
		if !k.matchesProfile(fullProfile) || k.reviewer != "user" {
			return nil
		}
	} else if !(p.readOnly && k.matchesProfile(readOnlyProfile) || p.workspace && k.matchesProfile(workspaceProfile)) {
		return nil
	}
	return &k
}
