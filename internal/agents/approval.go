package agents

import (
	"path"
	"strings"

	"tapit/protocol/approval"
)

// ApprovalScopeMatches ties the negotiated display to the agent's native
// rule syntax. The adapter still verifies the live proposal on each decision.
func ApprovalScopeMatches(agent string, d approval.Details) bool {
	if !d.Scoped() || !d.Valid() {
		return false
	}
	switch d.Operation {
	case "directory_read", "directory_write":
		return agent == "codex"
	case "read":
		if d.PersistentRule != "" {
			// Only a single literal file can be saved. A directory grant
			// requires its own conversation-scoped decision.
			return agent == "agy" && d.PersistentRule == "read_file("+d.Target+")" &&
				approval.PlainTextFileName(path.Base(d.Target)) && !strings.ContainsAny(d.Target, "*?[](){},|")
		}
		return agent == "agy" || agent == "cc"
	case "create", "replace", "overwrite":
		return agent == "cc" || agent == "agy" && d.Operation == "create"
	case "web_fetch":
		return agent == "cc" && (d.PersistentRule == "" || d.PersistentRule == "WebFetch(domain:"+d.Target+")")
	case "command":
		switch agent {
		case "cc":
			return d.PersistentArgv == nil && d.AllowSession == (d.SessionRule != "") &&
				(d.SessionRule == "" || d.SessionRule == "Bash("+d.Content+")") &&
				(d.PersistentRule == "" || d.PersistentScope == "project" && d.PersistentRule == "Bash("+d.Content+")")
		case "agy":
			return d.PersistentArgv == nil && d.PersistentRule == "" && d.AllowSession == (d.SessionRule != "")
		case "codex":
			return d.SessionRule == "" && d.PersistentRule == ""
		}
	}
	return false
}
