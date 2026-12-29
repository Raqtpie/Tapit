package codex

import (
	"context"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"tapit/protocol/model"
	"tapit/protocol/permission"
)

const (
	readOnlyProfile  = ":read-only"
	workspaceProfile = ":workspace"
	fullProfile      = ":danger-full-access"
)

// Only recognize built-in policies. Keep permission paths, rules and
// environment data local. Resume and settings events use different field names.
type nativePermissions struct {
	commandSettings
	ApprovalPolicy, Sandbox, SandboxPolicy, ActivePermissionProfile json.RawMessage
	ServiceTier                                                     json.RawMessage
	ApprovalsReviewer                                               string
	Cwd, Model, ModelProvider, ReasoningEffort, Effort              string
}

var displayProfile = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

type permissionKey struct {
	mode, sandbox, profile    string
	network, modified, legacy bool
	reviewer, policy          string
	writeRoot                 string // Single extra root. Eligibility requires independent verification on resume.
}
type permissionState struct {
	permissionKey
	selection
	commands commandSettings
	provider string
	tier     string
	revision string
	checked  time.Time
	changes  uint64
	idle     bool
	// Only this live subscription knows what it actually replaced.
	restore       string
	restoreLegacy bool
	profiles      profileAccess
}

// The legacy "sandbox" argument produces a null activePermissionProfile.
// Accept exactly the two built-in policy shapes observed on this host.
// Reconstruct these locally on restore, never forward untrusted host fields.
func legacySandbox(profile string) object {
	switch profile {
	case readOnlyProfile:
		return object{"type": "readOnly", "networkAccess": false}
	case workspaceProfile:
		return object{"type": "workspaceWrite", "networkAccess": false, "writableRoots": []any{},
			"excludeTmpdirEnvVar": false, "excludeSlashTmp": false}
	default:
		return nil
	}
}

// App Server versions use two names for the same built-in reviewer.
// Normalize both notifications and authoritative readback before comparing.
func canonicalReviewer(name string) string {
	if name == "guardian_subagent" {
		return "auto_review"
	}
	return name
}

func (p nativePermissions) key() permissionKey {
	k := permissionKey{mode: "custom", sandbox: "other", reviewer: canonicalReviewer(p.ApprovalsReviewer), policy: string(p.ApprovalPolicy)}
	raw := p.SandboxPolicy
	if raw == nil {
		raw = p.Sandbox
	}
	var sandbox struct {
		Type                                                string
		NetworkAccess, ExcludeTmpdirEnvVar, ExcludeSlashTmp bool
		WritableRoots                                       []string
	}
	if json.Unmarshal(raw, &sandbox) != nil {
		return k
	}
	switch sandbox.Type {
	case "workspaceWrite", "readOnly", "dangerFullAccess":
		k.sandbox = sandbox.Type
	default:
		return k
	}
	if string(p.ActivePermissionProfile) == "null" {
		var fields object
		if json.Unmarshal(raw, &fields) == nil {
			for _, id := range []string{readOnlyProfile, workspaceProfile} {
				if reflect.DeepEqual(fields, legacySandbox(id)) {
					k.profile, k.legacy = id, true
					break
				}
			}
		}
	} else if p.ActivePermissionProfile != nil {
		var active struct{ ID, Extends string }
		if json.Unmarshal(p.ActivePermissionProfile, &active) != nil {
			return k
		}
		k.profile = active.ID
		k.modified = active.Extends != ""
	}
	k.network = sandbox.NetworkAccess
	k.modified = k.modified || sandbox.ExcludeTmpdirEnvVar || sandbox.ExcludeSlashTmp
	if len(sandbox.WritableRoots) != 0 {
		if !k.legacy && k.matchesProfile(workspaceProfile) && len(sandbox.WritableRoots) == 1 && sandbox.WritableRoots[0] != "" {
			k.writeRoot = sandbox.WritableRoots[0]
		} else {
			k.modified = true
		}
	}
	if k.sandbox == "dangerFullAccess" {
		if k.policy == `"never"` {
			k.mode = "full-access"
		}
		return k
	}
	if k.profile != "" && k.profile != workspaceProfile && k.profile != readOnlyProfile {
		return k
	}
	if k.policy != `"on-request"` {
		return k
	}
	switch k.reviewer {
	case "user":
		k.mode = "on-request"
	case "auto_review":
		k.mode = "approve-for-me"
	}
	return k
}
func (p *permissionState) note(k permissionKey) {
	if p.revision == "" || p.permissionKey != k {
		p.revision = uuid.NewString()
		p.permissionKey = k
		if k.mode != "full-access" {
			p.restore = ""
			p.restoreLegacy = false
		}
	}
	p.checked = time.Now()
}
func (n nativePermissions) selection() selection {
	if n.SandboxPolicy != nil {
		return selection{n.Model, n.Effort}
	}
	return selection{n.Model, n.ReasoningEffort}
}
func (p *permissionState) noteSettings(n nativePermissions) {
	if p.selection != n.selection() || p.provider != n.ModelProvider || p.tier != string(n.ServiceTier) || !p.commands.same(n.commandSettings) {
		p.revision = ""
		p.commands = n.commandSettings
		p.selection, p.provider, p.tier = n.selection(), n.ModelProvider, string(n.ServiceTier)
	}
	p.note(n.key())
}
func (c *client) observeSettings(data json.RawMessage) {
	var ev struct {
		ThreadID       string
		ThreadSettings nativePermissions
	}
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.states[ev.ThreadID]; s != nil {
		p := &s.policy
		p.changes++
		if dir := ev.ThreadSettings.Cwd; dir != "" && dir != s.project.Dir {
			*p = permissionState{changes: p.changes}
			return
		}
		old, checked := p.revision, p.checked
		p.noteSettings(ev.ThreadSettings)
		// A notification has no authoritative thread status. Re-read on the
		// next poll after a material change, including changes by other clients.
		if old != p.revision {
			p.checked = time.Time{}
		} else {
			p.checked = checked
		}
	}
}

func (s *state) settingsIdle() bool {
	return s.policy.idle && !s.replaying && s.status != "running" && len(s.pending) == 0 && len(s.questions) == 0
}
func (p permissionState) restoreProfile() string {
	if p.restore == workspaceProfile && p.profiles.workspace {
		return workspaceProfile
	}
	// A full-access thread opened elsewhere or after a reconnect has no
	// verified baseline. Never assume it previously allowed workspace writes.
	return readOnlyProfile
}
func (k permissionKey) matchesProfile(profile string) bool {
	return k.profile == profile && (profile == workspaceProfile && k.sandbox == "workspaceWrite" ||
		profile == readOnlyProfile && k.sandbox == "readOnly" ||
		profile == fullProfile && k.sandbox == "dangerFullAccess")
}
func (s *state) permissionView(id string, allow bool) permission.Snapshot {
	p := s.policy
	out := permission.Snapshot{SessionID: prefix + id, Mode: p.mode, Sandbox: p.sandbox, Revision: p.revision, Choices: []string{}}
	if p.mode == "custom" && displayProfile.MatchString(p.profile) {
		out.Profile = p.profile
	}
	if !allow || !s.settingsIdle() || p.network {
		return out
	}
	native := p.matchesProfile(readOnlyProfile) || p.matchesProfile(workspaceProfile)
	if native && (p.mode == "on-request" || p.mode == "approve-for-me") {
		out.Choices = []string{"on-request", "approve-for-me"}
		if p.legacy {
			out.Choices = p.profiles.exitChoices(p.profile)
		}
		if !p.modified && (p.writeRoot == "" || p.writeRoot == p.profiles.visualization) && p.profiles.canEnter(p.profile) {
			out.Choices = append(out.Choices, "full-access")
		}
	} else if p.mode == "full-access" && p.matchesProfile(fullProfile) && !p.modified {
		out.Choices = p.profiles.exitChoices(p.restoreProfile())
		if len(out.Choices) != 0 {
			out.Choices = append(out.Choices, "full-access")
		}
	}
	return out
}

type liveSettings struct {
	collaboration     string
	permissions       permission.Snapshot
	model             model.Snapshot
	key               permissionKey
	restore, provider string
	restoreLegacy     bool
}

func (s *state) settingsView(id string, allow bool) liveSettings {
	p := s.policy
	m := model.Snapshot{SessionID: prefix + id, Model: p.model, Effort: p.effort, Revision: p.revision, Writable: p.model != "" && s.settingsIdle()}
	m.Fast = nativeFast(p.tier)
	if !m.Valid() {
		m = model.Snapshot{SessionID: prefix + id}
	}
	return liveSettings{permissions: s.permissionView(id, allow), model: m, key: p.permissionKey, restore: p.restoreProfile(), provider: p.provider,
		collaboration: p.commands.CollaborationMode.Mode, restoreLegacy: p.restoreLegacy && p.restore == p.restoreProfile()}
}

// Caller holds the session lock. Share one authoritative resume and one revision
// across model and permission reads. A bounded recheck covers missed events.
func (c *client) readSettings(ctx context.Context, id string, force bool) (liveSettings, error) {
	var zero liveSettings
	s, err := c.attach(ctx, id)
	if err != nil {
		return zero, err
	}
	c.mu.Lock()
	prior := s.policy
	if !force && c.states[id] == s && prior.revision != "" && time.Since(prior.checked) < 8*time.Second {
		view := s.settingsView(id, c.cfg.PermissionSwitch)
		c.mu.Unlock()
		return view, nil
	}
	c.mu.Unlock()
	var r struct {
		Thread                thread
		RuntimeWorkspaceRoots []string
		nativePermissions
	}
	if err := c.call(ctx, "thread/resume", object{"threadId": id, "excludeTurns": true}, &r); err != nil ||
		r.Thread.ID != id || !s.project.matches(r.Thread) || r.Cwd != "" && r.Cwd != s.project.Dir ||
		len(r.ApprovalPolicy) == 0 || r.ApprovalsReviewer == "" || r.Sandbox == nil {
		return zero, errUnavailable
	}
	var profiles profileAccess
	if c.cfg.PermissionSwitch && (c.cfg.FullAccess || r.key().legacy) && r.Thread.Status.Type == "idle" &&
		len(r.RuntimeWorkspaceRoots) > 0 {
		if visual, ok := settingsRoots(c.serverHome, r.Thread, r.RuntimeWorkspaceRoots, r.key()); ok {
			profiles = c.allowedProfiles(ctx, s.project.Dir)
			profiles.full = profiles.full && c.cfg.FullAccess
			profiles.visualization = visual
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[id] != s {
		return zero, errUnavailable
	}
	p := &s.policy
	// A concurrent change must not be overwritten by an earlier RPC result.
	if prior.changes != p.changes && (r.key() != p.permissionKey || r.selection() != p.selection || r.ModelProvider != p.provider || string(r.ServiceTier) != p.tier || !p.commands.same(r.commandSettings)) {
		return zero, errUnavailable
	}
	p.noteSettings(r.nativePermissions)
	p.idle = r.Thread.Status.Type == "idle"
	p.profiles = profiles
	return s.settingsView(id, c.cfg.PermissionSwitch), nil
}

func (c *client) Permissions(ctx context.Context, q permission.Read) (permission.Snapshot, error) {
	id := nativeID(q.SessionID)
	if !q.Valid() || id == "" {
		return permission.Snapshot{}, errUnavailable
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return permission.Snapshot{}, err
	}
	defer unlock()
	v, err := c.readSettings(ctx, id, false)
	return v.permissions, err
}

// thread/settings/update has no compare-and-swap. Check the live subscription
// again immediately before sending, invalidate the old token even on transport
// failure, and never retry a write. The RPC response itself contains no values.
func (c *client) updateSettings(ctx context.Context, id, revision string, fields object) (liveSettings, error) {
	c.mu.Lock()
	s := c.states[id]
	ok := s != nil && revision != "" && s.policy.revision == revision && s.settingsIdle()
	if ok {
		s.policy.revision = ""
		s.policy.checked = time.Time{}
	}
	c.mu.Unlock()
	if !ok {
		return liveSettings{}, errUnavailable
	}
	fields["threadId"] = id
	if err := c.call(ctx, "thread/settings/update", fields, nil); err != nil {
		return liveSettings{}, err
	}
	return c.readSettings(ctx, id, true)
}

func (c *client) SetPermissions(ctx context.Context, q permission.Set) (permission.Snapshot, error) {
	var zero permission.Snapshot
	id := nativeID(q.SessionID)
	if !c.cfg.PermissionSwitch || !q.Valid() || q.ResetToDefault || id == "" ||
		(q.Mode != "on-request" && q.Mode != "approve-for-me" && !(q.Mode == "full-access" && c.cfg.FullAccess)) {
		return zero, errUnavailable
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return zero, err
	}
	defer unlock()
	before, err := c.readSettings(ctx, id, true)
	old := before.permissions
	if err != nil || old.Revision != q.Revision || old.Mode == q.Mode || !slices.Contains(old.Choices, q.Mode) {
		return zero, errUnavailable
	}
	reviewer := "user"
	if q.Mode == "approve-for-me" {
		reviewer = "auto_review"
	}
	fields := object{"approvalsReviewer": reviewer}
	target := before.key.profile
	legacy := before.key.legacy
	switch {
	case q.Mode == "full-access":
		target = fullProfile
		legacy = false
		fields["permissions"], fields["approvalPolicy"] = target, "never"
	case old.Mode == "full-access":
		target = before.restore
		legacy = before.restoreLegacy
		fields["approvalPolicy"] = "on-request"
		if legacy {
			fields["sandboxPolicy"] = legacySandbox(target)
		} else {
			fields["permissions"] = target
		}
	}
	after, err := c.updateSettings(ctx, id, q.Revision, fields)
	now := after.permissions
	if err != nil || now.Mode != q.Mode || !after.key.matchesProfile(target) || after.key.legacy != legacy || after.key.reviewer != reviewer ||
		after.model.Model != before.model.Model || after.model.Effort != before.model.Effort || after.provider != before.provider ||
		after.key.network || after.key.modified != before.key.modified {
		return zero, errUnavailable
	}
	if q.Mode == "full-access" {
		// Remember only a confirmed transition by this adapter. A different
		// thread or a stale event must never supply the restoration profile.
		c.mu.Lock()
		defer c.mu.Unlock()
		s := c.states[id]
		if s == nil || s.policy.revision != now.Revision {
			return zero, errUnavailable
		}
		s.policy.restore = before.key.profile
		s.policy.restoreLegacy = before.key.legacy
		now = s.permissionView(id, c.cfg.PermissionSwitch)
	}
	return now, nil
}
