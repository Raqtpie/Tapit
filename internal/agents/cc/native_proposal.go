package cc

import (
	"bytes"
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"

	"tapit/protocol/approval"
)

// This is a projection of one authenticated PermissionRequest, not a list
// of rules supplied by the phone. The hook keeps its own copy and rebuilds
// exactly one update after the final receipt.
type nativeProposal struct {
	Scope   hookScope
	Offer   string
	Outside bool
}

// A single update for this PermissionRequest. Only the host can retain
// the rule or decide whether it applies to a later call.
type nativePermissionUpdate struct {
	tool, content, destination string
}

func (u nativePermissionUpdate) rule() string {
	return u.tool + "(" + u.content + ")"
}

var nativeWebPath = regexp.MustCompile("^[a-zA-Z0-9_./~-]*$")
var nativeDomain = regexp.MustCompile("^[a-z0-9-]+([.][a-z0-9-]+)*[.][a-z]{2,63}$")

func webTarget(raw string) (string, string, bool) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		!nativeDomain.MatchString(u.Host) || len(u.Host) > 253 || u.User != nil ||
		!nativeWebPath.MatchString(u.Path) || raw != u.Scheme+"://"+u.Host+u.Path {
		return "", "", false
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return "", "", false
		}
	}
	for _, s := range strings.Split(u.Host, ".") {
		if len(s) > 63 || s[0] == '-' || s[len(s)-1] == '-' || strings.HasPrefix(s, "xn--") {
			return "", "", false
		}
	}
	return u.Scheme, u.Host, true
}

func scopeLeaf(path string) bool {
	name := filepath.Base(path)
	return approval.PlainTextFileName(name) && leaf.MatchString(name) && !sensitiveName.MatchString(name) && !sensitiveSource.MatchString(name)
}

func (p nativeProposal) rule(path, content string) (string, string) {
	switch p.Scope.Tool {
	case "Bash":
		if !p.Outside && (p.Offer == "localSettings" || p.Offer == "session") && simpleCommand.MatchString(content) && len(content)+6 <= 1024 {
			return "Bash", content
		}
	case "WebFetch":
		if _, hostname, ok := webTarget(path); ok && p.Offer == "localSettings" && !p.Outside {
			return "WebFetch", "domain:" + hostname
		}
	case "Write", "Edit", "Read":
		if p.Offer == "directory" && !p.Outside && p.Scope.matchesFile(path) {
			name := "Edit"
			if p.Scope.Tool == "Read" {
				name = "Read"
			}
			return name, "/" + p.Scope.Directory + "/**"
		}
	}
	return "", ""
}

func (p nativeProposal) permissionUpdate(choice, path, content string) (nativePermissionUpdate, bool) {
	tool, inner := p.selectedRule(choice, path, content)
	if tool == "" {
		return nativePermissionUpdate{}, false
	}
	update := nativePermissionUpdate{tool: tool, content: inner, destination: "session"}
	action, _ := directoryChoice(choice)
	switch action {
	case "session":
		return update, tool == "Bash" && p.Scope.Session
	case "directory_session":
		if p.Scope.Dynamic {
			dir := strings.TrimSuffix(strings.TrimPrefix(inner, "/"), "/**")
			if hintIdentity(project{Path: dir}) == "" {
				return nativePermissionUpdate{}, false
			}
		}
		return update, tool == "Read" || tool == "Edit"
	case "persistent":
		update.destination = "localSettings"
		return update, (tool == "Bash" || tool == "WebFetch") && p.Offer == "localSettings" && p.Scope.Persistent
	}
	return nativePermissionUpdate{}, false
}

func (n nativeHookNote) proposal() (nativeProposal, bool) {
	if n.Scope == "" {
		return nativeProposal{}, n.Offer == "" && !n.OutsideSandbox && n.Tool != "Read" && n.Tool != "WebFetch"
	}
	scope, ok := parseHookScope(n.Scope)
	if !ok || scope.Tool != n.Tool || n.OutsideSandbox && (!scope.Outside || n.Offer != "") {
		return nativeProposal{}, false
	}
	p := nativeProposal{Scope: scope.forFile(n.File), Offer: n.Offer, Outside: n.OutsideSandbox}
	if n.Offer != "" {
		if tool, _ := p.rule(n.File, n.Content); tool == "" {
			return nativeProposal{}, false
		}
	}
	return p, true
}

// Recognize only an exact host suggestion. Never return its full array:
// localSettings is persistent, and setMode would change unrelated tools.
func (n nativeHookNote) nativeOffer(raw json.RawMessage, scope hookScope) string {
	var updates []json.RawMessage
	if n.OutsideSandbox || scope.Tool != n.Tool || n.Phase != "request" || json.Unmarshal(raw, &updates) != nil ||
		len(updates) == 0 || len(updates) > 3 {
		return ""
	}
	var offer string
	seen := map[string]bool{}
	for _, raw := range updates {
		m := hostHookFields(bytes.NewReader(raw), nativeHookInLimit, "type", "rules", "behavior", "destination", "mode", "directories")
		kind, dest := planHookString(m["type"]), planHookString(m["destination"])
		if seen[kind] {
			return ""
		}
		seen[kind] = true
		switch kind {
		case "setMode":
			// Ignore the companion option, never translate it into a rule.
			if len(m) != 3 || dest != "session" || planHookString(m["mode"]) != "acceptEdits" ||
				(n.Tool != "Write" && n.Tool != "Edit" && n.Tool != "Bash") {
				return ""
			}
		case "addDirectories":
			var dirs []json.RawMessage
			if len(m) != 3 || dest != "session" || json.Unmarshal(m["directories"], &dirs) != nil || len(dirs) != 1 {
				return ""
			}
			dir := planHookString(dirs[0])
			if n.Tool == "Bash" && dir == n.Path {
				continue
			}
			if (n.Tool != "Write" && n.Tool != "Edit") || scope.Directory == "" || dir != scope.Directory ||
				!scope.matchesFile(n.File) || offer != "" {
				return ""
			}
			offer = "directory"
		case "addRules":
			var rules []json.RawMessage
			if len(m) != 4 || planHookString(m["behavior"]) != "allow" || json.Unmarshal(m["rules"], &rules) != nil ||
				len(rules) != 1 || offer != "" {
				return ""
			}
			got := hostHookFields(bytes.NewReader(rules[0]), nativeHookInLimit, "toolName", "ruleContent")
			offer = dest
			if (n.Tool == "Read" || n.Tool == "Write" || n.Tool == "Edit") && dest == "session" {
				offer = "directory"
			}
			if (n.Tool == "Read" || n.Tool == "Write" || n.Tool == "Edit") && dest != "session" {
				return ""
			}
			tool, inner := (nativeProposal{Scope: scope, Offer: offer}).rule(n.File, n.Content)
			if tool == "" || planHookString(got["toolName"]) != tool || planHookString(got["ruleContent"]) != inner {
				return ""
			}
		default:
			return ""
		}
	}
	return offer
}

func (n nativeHookNote) finalReply(choice string) string {
	if choice == "deny" {
		return planHookDeny
	}
	p, ok := n.proposal()
	if !ok {
		return planHookPass
	}
	if choice == "once" {
		return nativeHookOnce
	}
	u, ok := p.permissionUpdate(choice, n.File, n.Content)
	if !ok {
		return planHookPass
	}
	update := map[string]any{"type": "addRules", "behavior": "allow", "destination": u.destination,
		"rules": []any{map[string]string{"toolName": u.tool, "ruleContent": u.content}}}
	decision := map[string]any{"behavior": "allow", "updatedPermissions": []any{update}}
	reply, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": decision}})
	return string(reply) + "\n"
}
