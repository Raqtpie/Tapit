package protocol

import (
	"slices"
	"strings"

	"tapit/protocol/approval"
)

// A directory grant is always relative to the host's exact immutable offer.
// Path is for display only. Decisions may only name a number of parent levels.
type Directory struct {
	Path   string `json:"path"`
	Access string `json:"access"`
}

// Rule is a host-rendered display string OR an ordered argument prefix. No
// second JSON decoding is required by a client. Neither is executable input.
type Rule struct {
	Display string   `json:"display,omitempty"`
	Prefix  []string `json:"prefix,omitempty"`
}

func (r Rule) Valid() bool {
	if r.Prefix == nil {
		return id(r.Display)
	}
	if r.Display != "" || len(r.Prefix) == 0 {
		return false
	}
	for _, arg := range r.Prefix {
		if !id(arg) {
			return false
		}
	}
	return true
}

type Grant struct {
	Choice string `json:"choice"`
	Scope  string `json:"scope"`
	Rule   *Rule  `json:"rule,omitempty"`
}

type FileChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Diff string `json:"diff"`
}

// Negative is the host's semantics for deny. Grants are the complete set of
// affirmative choices offered by the host for this request, not global modes.
type ApprovalRequest struct {
	approval.Ref
	HostManaged     bool         `json:"host_managed,omitempty"`
	ExpiresAtMS     int64        `json:"expires_at_ms"`
	Operation       string       `json:"operation"`
	TargetKind      string       `json:"target_kind"`
	Target          string       `json:"target,omitempty"`
	Content         string       `json:"content"`
	Negative        string       `json:"negative"`
	NetworkProtocol string       `json:"network_protocol,omitempty"`
	OutsideSandbox  bool         `json:"outside_sandbox,omitempty"`
	Directory       *Directory   `json:"directory,omitempty"`
	Changes         []FileChange `json:"changes,omitempty"`
	Grants          []Grant      `json:"grants"`
}

func (ApprovalRequest) Kind() string { return "approval.request" }
func (v ApprovalRequest) Valid() bool {
	if !validRef(v.Ref) || v.ExpiresAtMS < 0 || v.HostManaged != (v.ExpiresAtMS == 0) ||
		(v.Negative != "decline" && v.Negative != "cancel") || !text(v.Content) {
		return false
	}
	if (v.Operation == "network" || v.Operation == "web_fetch") != (v.NetworkProtocol != "") ||
		v.OutsideSandbox && v.Operation != "command" || v.Operation != "patch" && v.Changes != nil {
		return false
	}
	if v.Directory != nil {
		dir := v.Directory
		if !v.HostManaged || !id(dir.Path) || dir.Access != "read" && dir.Access != "write" {
			return false
		}
		if v.Operation != "directory" && v.TargetKind != "file" {
			return false
		}
	}
	switch v.Operation {
	case "directory":
		if v.Directory == nil || v.TargetKind != "directory" || v.Target != "" || v.Content != "" {
			return false
		}
	case "read", "create", "overwrite", "replace", "command_file_write":
		if v.TargetKind != "file" || !id(v.Target) {
			return false
		}
		if v.Directory != nil && ((v.Operation == "read") != (v.Directory.Access == "read") || v.Operation == "command_file_write") {
			return false
		}
		if v.Operation == "read" && v.Content != "" || v.Operation == "command_file_write" && strings.TrimSpace(v.Content) == "" {
			return false
		}
	case "network", "web_fetch":
		if v.TargetKind != "host" || !id(v.Target) || !token(v.NetworkProtocol) && v.NetworkProtocol != "socks5Tcp" && v.NetworkProtocol != "socks5Udp" {
			return false
		}
		if v.Operation == "web_fetch" && v.Content != "" {
			return false
		}
	case "command":
		if v.TargetKind != "project" || !id(v.Target) || strings.TrimSpace(v.Content) == "" {
			return false
		}
	case "patch":
		if v.TargetKind != "changes" || v.Target != "" || v.Content != "" || len(v.Changes) == 0 {
			return false
		}
		paths := map[string]bool{}
		for _, ch := range v.Changes {
			if paths[ch.Path] || !id(ch.Path) || !text(ch.Diff) || (ch.Kind != "add" && ch.Kind != "update" && ch.Kind != "delete") || ch.Kind == "update" && ch.Diff == "" {
				return false
			}
			paths[ch.Path] = true
		}
	default:
		return false
	}

	offered := map[string]bool{}
	for _, g := range v.Grants {
		if offered[g.Choice] || g.Rule != nil && !g.Rule.Valid() {
			return false
		}
		offered[g.Choice] = true
		switch g.Choice {
		case "once":
			if g.Rule != nil || (g.Scope != "operation" && g.Scope != "turn") || (g.Scope == "turn") != (v.Operation == "directory") {
				return false
			}
		case "session":
			if g.Scope != "session" || v.Operation != "command" && v.Operation != "network" && v.Operation != "directory" || g.Rule != nil && v.Operation != "command" {
				return false
			}
		case "directory_session":
			if g.Scope != "session" || v.Directory == nil || v.Operation == "directory" || g.Rule != nil {
				return false
			}
		case "persistent":
			if !v.HostManaged || g.Rule == nil || g.Scope != "user" && g.Scope != "project" ||
				v.Operation != "command" && v.Operation != "web_fetch" && v.Operation != "read" ||
				g.Rule.Prefix != nil && v.Operation != "command" {
				return false
			}
		default:
			return false
		}
	}
	return offered["once"] && (v.Directory == nil || v.Operation == "directory" || offered["directory_session"])
}

type ApprovalDecision struct {
	approval.Ref
	DirectoryLevels uint16 `json:"directory_levels,omitempty"`
	Choice          string `json:"choice"`
}

func (ApprovalDecision) Kind() string { return "approval.decision" }
func validRef(ref approval.Ref) bool {
	return id(ref.ApprovalID) && id(ref.InstanceID) && id(ref.SessionID) && id(ref.TurnID) && id(ref.CallID)
}
func (v ApprovalDecision) Valid() bool { return validRef(v.Ref) && approval.Decision(v).Valid() }
func (v ApprovalDecision) HostRequest() (approval.Decision, bool) {
	return approval.Decision(v), v.Valid()
}

// ValidateDecision does not replace the adapter's native liveness and target
// checks; this checks the exact offer and display semantics in isolation.
func (v ApprovalRequest) ValidateDecision(d ApprovalDecision, nowMS int64) bool {
	if !v.Valid() || !d.Valid() || v.Ref != d.Ref || nowMS < 0 || !v.HostManaged && nowMS >= v.ExpiresAtMS {
		return false
	}
	return d.Choice == "deny" || slices.ContainsFunc(v.Grants, func(g Grant) bool { return g.Choice == d.Choice })
}

// HostApproval creates a display contract from validated host metadata.
func HostApproval(r approval.Request) (ApprovalRequest, bool) {
	if !r.Valid() {
		return ApprovalRequest{}, false
	}
	d := r.Details
	v := ApprovalRequest{Ref: r.Ref, HostManaged: r.HostManaged, ExpiresAtMS: r.ExpiresAtMS, Operation: d.Operation,
		TargetKind: d.TargetKind, Target: d.Target, Negative: d.Negative, Content: d.Content,
		NetworkProtocol: d.NetworkProtocol, OutsideSandbox: d.OutsideSandbox,
		Grants: []Grant{{Choice: "once", Scope: "operation"}}}
	for _, ch := range d.Changes {
		v.Changes = append(v.Changes, FileChange(ch))
	}
	if d.Operation == "directory_read" || d.Operation == "directory_write" {
		v.Operation = "directory"
		v.Directory = &Directory{Path: d.Target, Access: strings.TrimPrefix(d.Operation, "directory_")}
		v.Target = ""
		v.Grants[0].Scope = "turn"
	}
	if d.SessionDirectory != "" {
		v.Directory = &Directory{Path: d.SessionDirectory, Access: d.DirectoryAccess}
		v.Grants = append(v.Grants, Grant{Choice: "directory_session", Scope: "session"})
	}
	if d.AllowSession {
		g := Grant{Choice: "session", Scope: "session"}
		if d.SessionRule != "" {
			g.Rule = &Rule{Display: d.SessionRule}
		}
		v.Grants = append(v.Grants, g)
	}
	if d.PersistentRule != "" || d.PersistentArgv != nil {
		r := Rule{Display: d.PersistentRule, Prefix: slices.Clone(d.PersistentArgv)}
		v.Grants = append(v.Grants, Grant{Choice: "persistent", Scope: d.PersistentScope, Rule: &r})
	}
	if !v.Valid() {
		return ApprovalRequest{}, false
	}
	return v, true
}

func (v ApprovalRequest) View() (approval.Request, bool) {
	if !v.Valid() {
		return approval.Request{}, false
	}
	d := approval.Details{Operation: v.Operation, TargetKind: v.TargetKind, Target: v.Target, Negative: v.Negative,
		Content: v.Content, NetworkProtocol: v.NetworkProtocol, OutsideSandbox: v.OutsideSandbox}
	for _, ch := range v.Changes {
		d.Changes = append(d.Changes, approval.Change(ch))
	}
	if v.Directory != nil {
		if v.Operation == "directory" {
			d.Operation = "directory_" + v.Directory.Access
			d.Target = v.Directory.Path
		} else {
			d.SessionDirectory = v.Directory.Path
			d.DirectoryAccess = v.Directory.Access
		}
	}
	for _, g := range v.Grants {
		switch g.Choice {
		case "session":
			d.AllowSession = true
			if g.Rule != nil {
				if g.Rule.Prefix != nil {
					return approval.Request{}, false
				}
				d.SessionRule = g.Rule.Display
			}
		case "persistent":
			d.PersistentScope = g.Scope
			d.PersistentRule = g.Rule.Display
			d.PersistentArgv = slices.Clone(g.Rule.Prefix)
		}
	}
	r := approval.Request{Ref: v.Ref, HostManaged: v.HostManaged, ExpiresAtMS: v.ExpiresAtMS, Details: &d}
	if !r.Valid() {
		return approval.Request{}, false
	}
	return r, true
}
