package agy

import (
	"path/filepath"
	"regexp"
	"strings"

	"tapit/internal/agents"
	"tapit/protocol/approval"
)

func (c *Client) canApprove() bool {
	return c.DynamicRead || c.DynamicWrite || c.WriteEnabled || c.EditEnabled || c.CommandsEnabled && c.NativeCommandEnabled && c.CommandProject != "" || c.SessionWriteRoot != "" || c.SessionReadRoot != ""
}

func (c *Client) scopedCommands() bool {
	return c.CommandsEnabled && c.NativeCommandEnabled && c.CommandProject != "" &&
		(c.SessionApprovals || c.OutsideSandbox)
}

func (c *Client) approvalScopes() bool {
	return c.DynamicRead || c.DynamicWrite || c.SessionReadRoot != "" || c.SessionWriteRoot != "" || c.scopedCommands()
}

var literalPrefix = regexp.MustCompile(`^[a-zA-Z0-9_./+-]+( [a-zA-Z0-9_./+-]+)*$`)

func matchesPrefix(line, rule string) bool {
	return len(rule) <= 1024 && literalPrefix.MatchString(rule) &&
		(line == rule || strings.HasPrefix(line, rule+" "))
}

// Check the exact scope, including the independently authorized fixed roots.
func (c *Client) scopedOffer(d approval.Details) bool {
	if d.Negative != "decline" || !agents.ApprovalScopeMatches("agy", d) {
		return false
	}
	switch d.Operation {
	case "read":
		if d.PersistentRule != "" && (!c.PersistentRead || c.DynamicRead || c.SessionReadRoot != d.SessionDirectory) {
			return false
		}
		return (c.DynamicRead || c.SessionReadRoot == d.SessionDirectory && approval.PlainTextFileName(filepath.Base(d.Target))) && literalSessionDirectory(d.SessionDirectory)
	case "create":
		return (c.DynamicWrite || c.SessionWriteRoot == d.SessionDirectory && approval.PlainTextFileName(filepath.Base(d.Target))) &&
			d.DirectoryAccess == "write" && len(d.Content) <= 4096 && literalSessionDirectory(d.SessionDirectory)
	case "command":
		if !c.scopedCommands() || d.TargetKind != "project" || d.Target != c.CommandProject ||
			d.OutsideSandbox && !c.OutsideSandbox || len(d.Content) > 5000 ||
			d.AllowSession && (!c.SessionApprovals || !matchesPrefix(d.Content, d.SessionRule)) {
			return false
		}
		// The verified desktop command offer is once or conversation only.
		// Neither an old command preference nor a file grant may widen it.
		return d.PersistentRule == "" && d.PersistentScope == "" && (d.AllowSession || d.OutsideSandbox)
	}
	return false
}

// The worker re-reads the exact pending host request before any decision.
// A capability here only permits forwarding a choice for that check.
func (c *Client) canDecide(choice string) bool {
	switch choice {
	case "once", "deny":
		return c.canApprove()
	case "directory_session":
		return c.DynamicRead || c.DynamicWrite || c.SessionReadRoot != "" || c.SessionWriteRoot != ""
	case "session":
		return c.scopedCommands() && c.SessionApprovals
	case "persistent":
		return c.PersistentRead && !c.DynamicRead && c.SessionReadRoot != ""
	}
	return false
}
