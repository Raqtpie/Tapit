package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"tapit/internal/platform/fsutil"
	"tapit/protocol/approval"
)

func (s settings) hasApprovalScopes() bool {
	return s.DynamicDirectories || s.SessionReadRoot != "" || s.SessionWriteRoot != "" ||
		s.Commands && (s.OutsideSandbox || s.PersistentApprovals)
}

func scopedRoot(name string, projects []project) (string, string) {
	if !approval.ValidSessionDirectory(name) {
		return "", ""
	}
	name = fsutil.RegistrationPath(name)
	for _, p := range projects {
		if underProject(p, name) {
			return name, scopeIdentity(name)
		}
	}
	return "", ""
}

func scopeIdentity(path string) string {
	if !approval.ValidSessionDirectory(path) {
		return ""
	}
	dir, err := directory(path)
	if err != nil || dir != path {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	identity, ok := fsutil.IdentityAt(path, info)
	if !ok || !info.IsDir() {
		return ""
	}
	return identity.ID()
}

func underProject(p project, path string) bool {
	rel, err := filepath.Rel(p.Dir, path)
	return !p.general() && err == nil && filepath.IsLocal(rel)
}

// An independent directory grant is for the rest of this turn or session.
// Keep the directory identity and the exact access. Never derive either
// from a command string, a grantRoot hint, a patch or a phone response.
type directoryGrant struct {
	path, access string
	identity     string
}

func (g *directoryGrant) unchanged(cfg settings) bool {
	expected, id := cfg.SessionReadRoot, cfg.SessionReadIdentity
	if g.access == "write" {
		expected, id = cfg.SessionWriteRoot, cfg.SessionWriteIdentity
	}
	if expected == "" && cfg.DynamicDirectories {
		expected, id = g.path, g.identity
	}
	return expected == g.path && id != "" && id == g.identity && scopeIdentity(g.path) == id
}

func directoryOffer(cfg settings, p project, raw json.RawMessage) *directoryGrant {
	if len(raw) > 16384 || !utf8.Valid(raw) || !cfg.DynamicDirectories && (p.general() || cfg.SessionReadRoot == "" && cfg.SessionWriteRoot == "") {
		return nil
	}
	m := permissionSubset(raw, "threadId", "turnId", "itemId", "startedAtMs", "environmentId", "cwd", "reason", "permissions")
	var cwd string
	if string(m["environmentId"]) != `"local"` || json.Unmarshal(m["cwd"], &cwd) != nil || cwd != p.Dir {
		return nil
	}
	profile := permissionFields(m["permissions"], "network", "fileSystem")
	fs := permissionFields(profile["fileSystem"], "read", "write", "entries")
	var entries []json.RawMessage
	if string(profile["network"]) != "null" || json.Unmarshal(fs["entries"], &entries) != nil || len(entries) != 1 {
		return nil
	}
	entry := permissionFields(entries[0], "path", "access")
	path := permissionFields(entry["path"], "type", "path")
	access, other, root := "read", "write", cfg.SessionReadRoot
	if string(entry["access"]) == `"write"` {
		access, other, root = "write", "read", cfg.SessionWriteRoot
	} else if string(entry["access"]) != `"read"` {
		return nil
	}
	var list []string
	var target string
	if string(fs[other]) != "null" || string(path["type"]) != `"path"` ||
		json.Unmarshal(fs[access], &list) != nil || len(list) != 1 ||
		json.Unmarshal(path["path"], &target) != nil || target != list[0] || !approval.ValidSessionDirectory(target) {
		return nil
	}
	// With no explicit pin the host's request is the entire offer. The
	// phone can choose its duration, but cannot append any path to it.
	if root != "" && (target != root || !underProject(p, target)) || root == "" && !cfg.DynamicDirectories {
		return nil
	}
	g := &directoryGrant{path: target, access: access, identity: scopeIdentity(target)}
	if !g.unchanged(cfg) {
		return nil
	}
	return g
}

func (g *directoryGrant) result(choice string) object {
	if choice == "deny" {
		return object{"permissions": object{}, "scope": "turn"}
	}
	scope := "turn"
	if choice == "session" {
		scope = "session"
	}
	entry := object{"path": object{"type": "path", "path": g.path}, "access": g.access}
	fs := object{g.access: []string{g.path}, "entries": []object{entry}}
	return object{"permissions": object{"fileSystem": fs}, "scope": scope}
}

// Accept exactly one command prefix offered by the host in BOTH fields.
// Reject a different, multiple, malformed or network-policy amendment.
// The phone receives the argument vector for display. Only the exact native
// proposal can be submitted to the host, never an argument from the phone.
func commandRule(raw json.RawMessage) ([]string, json.RawMessage) {
	if len(raw) > 32768 || !utf8.Valid(raw) {
		return nil, nil
	}
	m := permissionSubset(raw, "threadId", "turnId", "itemId", "startedAtMs", "kind", "environmentId", "cwd", "command", "reason",
		"approvalId", "networkApprovalContext", "commandActions", "additionalPermissions", "proposedExecpolicyAmendment",
		"proposedNetworkPolicyAmendments", "availableDecisions")
	if string(m["kind"]) != `"command"` || string(m["environmentId"]) != `"local"` {
		return nil, nil
	}
	for _, k := range []string{"approvalId", "additionalPermissions", "networkApprovalContext", "proposedNetworkPolicyAmendments"} {
		if b := m[k]; b != nil && string(b) != "null" {
			return nil, nil
		}
	}
	var prefix []string
	var offers []json.RawMessage
	if json.Unmarshal(m["proposedExecpolicyAmendment"], &prefix) != nil || len(prefix) == 0 || len(prefix) > 64 ||
		json.Unmarshal(m["availableDecisions"], &offers) != nil {
		return nil, nil
	}
	for _, token := range prefix {
		if strings.TrimSpace(token) == "" || strings.TrimSpace(token) != token || strings.IndexFunc(token, func(r rune) bool {
			return r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029'
		}) >= 0 {
			return nil, nil
		}
	}
	var selected json.RawMessage
	for _, choice := range offers {
		switch string(choice) {
		case `"accept"`, `"acceptForSession"`, `"decline"`, `"cancel"`:
			continue
		}
		outer := permissionFields(choice, "acceptWithExecpolicyAmendment")
		inner := permissionFields(outer["acceptWithExecpolicyAmendment"], "execpolicy_amendment")
		var tokens []string
		if selected != nil || json.Unmarshal(inner["execpolicy_amendment"], &tokens) != nil || !slices.Equal(tokens, prefix) {
			return nil, nil
		}
		selected = choice
	}
	if selected == nil {
		return nil, nil
	}
	if len(m["proposedExecpolicyAmendment"]) > 1024 {
		return nil, nil
	}
	return prefix, selected
}

func (r *request) offers(cfg settings, choice string) bool {
	switch choice {
	case "deny", "once":
		return true
	case "session":
		return r.directory != nil || r.allowSession && cfg.SessionApprovals && (cfg.Commands || cfg.NetworkApprovals)
	case "persistent":
		return cfg.Commands && cfg.PersistentApprovals && len(r.ruleSource) > 0 && r.msg.Details != nil &&
			len(r.msg.Details.PersistentArgv) > 0 && r.msg.Details.PersistentScope == "user"
	}
	return false
}

// The decision contains a reference and a choice, never a target. Use
// only the still-pending local request to construct the native response.
func (r *request) result(cfg settings, choice string) (object, bool) {
	if !r.offers(cfg, choice) {
		return nil, false
	}
	if r.directory != nil {
		if choice != "deny" && !r.directory.unchanged(cfg) {
			return nil, false
		}
		return r.directory.result(choice), true
	}
	if choice == "deny" {
		return object{"decision": r.negative}, true
	}
	for _, file := range r.files {
		if !file.unchanged() {
			return nil, false
		}
	}
	if choice == "persistent" {
		rule, answer := commandRule(r.ruleSource)
		if answer == nil || !slices.Equal(rule, r.msg.Details.PersistentArgv) {
			return nil, false
		}
		return object{"decision": answer}, true
	}
	if choice == "session" {
		return object{"decision": "acceptForSession"}, true
	}
	return object{"decision": "accept"}, true
}
