package session

import "strings"

// Manage always targets an existing conversation on a specific host.
// An action edits the host's own catalog, never files in the workspace.
type Manage struct {
	SessionID string `json:"session_id"`
	Project   string `json:"project"`
	Action    string `json:"action"`
	Confirmed bool   `json:"confirmed"`
}

func (Manage) Kind() string { return "session.manage" }
func (v Manage) Valid() bool {
	return (v.Action == "archive" || v.Action == "delete") && v.Confirmed &&
		validTarget(v.SessionID) && validTarget(v.Project)
}

func validTarget(s string) bool {
	return s != "" && len(s) <= 256 && s == strings.TrimSpace(s) && !strings.ContainsAny(s, "\x00\n\r\t")
}

func validStartMode(agent, mode string) bool {
	switch agent {
	case "codex":
		return mode == "on-request" || mode == "approve-for-me" || mode == "full-access"
	case "cc":
		return mode == "default" || mode == "auto" || mode == "plan" || mode == "acceptEdits" || mode == "bypassPermissions" || mode == "dontAsk"
	case "agy":
		return mode == "review" || mode == "auto" || mode == "turbo"
	}
	return false
}
