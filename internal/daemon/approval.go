package daemon

import (
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func hasApprovalScopes(a agents.Runtime) bool {
	return hasCapability(a, "approval.scopes")
}

// A desktop prompt is a non-actionable status of the current turn. It
// cannot acquire an approval Ref or be converted into an authorization.
func desktopApprovalHint(a agents.Runtime, name string) bool {
	return name == "cc" && hasCapability(a, "approval.desktop-prompt")
}

// This checks routing only. The adapter also requires the exact live Ref,
// the original host offer and the relevant, separately enabled local option.
func approvalChoiceEnabled(a agents.Runtime, name, choice string) bool {
	switch choice {
	case "once", "deny":
		return true
	case "persistent":
		return (name == "cc" || name == "codex" || name == "agy") && hasApprovalScopes(a)
	case "session":
		return name == "codex" || (name == "cc" || name == "agy") && hasApprovalScopes(a)
	case "directory_session":
		return (name == "cc" || name == "agy") && hasApprovalScopes(a)
	}
	return false
}

// Keep the native lifetime for the host. Only request typed offers that
// this particular reader can display, so an invisible card cannot mask the
// next eligible offer or a question in the same conversation.
func hostRead(a agents.Runtime, name string, v session.Read) session.Read {
	q := v
	q.Follow = false
	q.IncludePromptSuggestion = v.IncludePromptSuggestion && (name == "cc" || name == "codex") && hasCapability(a, "session.prompt-suggestion")
	q.IncludeApprovalExpiry = false
	q.IncludeContinuationState = false
	q.IncludeHostLifetime = true
	q.IncludeNetwork = name == "codex" && v.IncludeApprovalDetails && v.IncludeNetwork
	q.IncludeCommandFile = name == "codex" && v.IncludeApprovalDetails && v.IncludeCommandFile
	q.IncludeChanges = v.IncludeApprovalDetails && v.IncludeChanges
	q.IncludeApprovalScopes = v.IncludeApprovalScopes && v.IncludeApprovalDetails && v.IncludeHostLifetime && hasApprovalScopes(a)
	q.IncludeDesktopApproval = v.IncludeDesktopApproval && desktopApprovalHint(a, name)
	return q
}

// Never shrink an offer to fit a reader. An unnegotiated option or a
// mismatched native request makes the entire card unavailable.
func approvalReply(name string, v, host session.Read, p approval.Request) (approval.Request, bool) {
	if !v.IncludeApprovalDetails || !p.Valid() || p.SessionID != v.SessionID ||
		!p.ActiveAt(time.Now().UnixMilli()) || p.HostManaged && !v.IncludeHostLifetime {
		return approval.Request{}, false
	}
	d := p.Details
	if d.AllowSession && !v.IncludeSessionChoice || (d.Operation == "replace" || d.Operation == "patch") && !host.IncludeChanges {
		return approval.Request{}, false
	}
	if d.Scoped() {
		if !host.IncludeApprovalScopes || !agents.ApprovalScopeMatches(name, *d) {
			return approval.Request{}, false
		}
	} else if d.AllowSession && name != "codex" ||
		d.Operation == "command_file_write" && !host.IncludeCommandFile ||
		d.Operation == "network" && !host.IncludeNetwork {
		return approval.Request{}, false
	}
	return p, true
}
