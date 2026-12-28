package codex

import (
	"context"
	"encoding/json"
	"slices"
)

// Only inspect the built-ins and effective policy allowlists. App Server
// rechecks managed requirements when it applies the actual settings update.
type profileAccess struct {
	visualization             string
	workspace, readOnly, full bool
	user, auto                bool
}

func (p profileAccess) canEnter(current string) bool {
	// Do not offer full access if we cannot also offer a safe way back.
	return p.full && p.user && p.readOnly && (current == readOnlyProfile || current == workspaceProfile && p.workspace)
}
func (p profileAccess) exitChoices(target string) []string {
	out := []string{}
	if !(target == workspaceProfile && p.workspace || target == readOnlyProfile && p.readOnly) {
		return out
	}
	if p.user {
		out = append(out, "on-request")
	}
	if p.auto {
		out = append(out, "approve-for-me")
	}
	return out
}

type managedRequirements struct {
	AllowedApprovalPolicies                        []json.RawMessage
	AllowedApprovalsReviewers, AllowedSandboxModes []string
}

func (r managedRequirements) permits(allowed []string, mode string) bool {
	return allowed == nil || slices.Contains(allowed, mode)
}
func (r managedRequirements) permitsPolicy(policy string) bool {
	return r.AllowedApprovalPolicies == nil || slices.ContainsFunc(r.AllowedApprovalPolicies, func(raw json.RawMessage) bool {
		return string(raw) == `"`+policy+`"`
	})
}

func (c *client) allowedProfiles(ctx context.Context, dir string) profileAccess {
	var zero profileAccess
	// Omitted or null requirements mean no managed overrides. An invalid
	// response or malformed allowlist must still disable profile changes.
	var response *struct{ Requirements managedRequirements }
	if c.call(ctx, "configRequirements/read", object{}, &response) != nil || response == nil {
		return zero
	}
	rules := response.Requirements
	var p profileAccess
	params := object{"cwd": dir, "limit": 100}
	seen := map[string]bool{}
	for {
		var rows page[struct {
			ID      string
			Allowed bool
		}]
		if c.call(ctx, "permissionProfile/list", params, &rows) != nil {
			return zero
		}
		for _, row := range rows.Data {
			switch row.ID {
			case fullProfile:
				p.full = row.Allowed && rules.permits(rules.AllowedSandboxModes, "danger-full-access") && rules.permitsPolicy("never")
			case workspaceProfile:
				p.workspace = row.Allowed && rules.permits(rules.AllowedSandboxModes, "workspace-write")
			case readOnlyProfile:
				p.readOnly = row.Allowed && rules.permits(rules.AllowedSandboxModes, "read-only")
			}
		}
		if rows.NextCursor == "" {
			break
		}
		if seen[rows.NextCursor] {
			return zero
		}
		seen[rows.NextCursor] = true
		params["cursor"] = rows.NextCursor
	}
	p.user = rules.permitsPolicy("on-request") && rules.permits(rules.AllowedApprovalsReviewers, "user")
	p.auto = rules.permitsPolicy("on-request") && (rules.AllowedApprovalsReviewers == nil ||
		slices.ContainsFunc(rules.AllowedApprovalsReviewers, func(name string) bool {
			return canonicalReviewer(name) == "auto_review"
		}))
	return p
}
