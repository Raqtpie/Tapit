package cli

import (
	"errors"
	"path/filepath"
)

// Requested scope only enables presenting that option. Only the corresponding
// live host offer, reviewed and accepted by the user, can produce a grant.
func (f connectionFlags) checkApprovalScopes(name string) error {
	if f.sessionReadRoot != "" && !filepath.IsAbs(f.sessionReadRoot) || f.sessionWriteRoot != "" && !filepath.IsAbs(f.sessionWriteRoot) {
		return errors.New("--session-read-root and --session-write-root require absolute directories")
	}
	directory := f.sessionReadRoot != "" || f.sessionWriteRoot != ""
	if name == "codex" && directory && len(f.projects) == 0 {
		return errors.New("Codex directory approvals require an explicit --project")
	}
	if name == "cc" && (directory || f.webFetchApprovals || f.sessionApprovals || f.persistentApprovals || f.outsideSandbox) {
		if !f.userPlugin || len(f.projects) == 0 {
			return errors.New("CC scoped approvals require --user-plugin and an explicit --project")
		}
		if f.sessionWriteRoot != "" && f.dir == "" && f.editRoot == "" {
			return errors.New("CC --session-write-root requires --write-root or --edit-root")
		}
	}
	if f.webFetchApprovals && name != "cc" {
		return errors.New("--web-fetch-approval requires connect cc")
	}
	command := name == "codex" && f.commands || name == "agy" && f.nativeCommand && f.commandRoot != "" ||
		name == "cc" && f.commandRoot != ""
	if f.sessionApprovals && !command && !(name == "codex" && f.networkApprovals) {
		return errors.New("--allow-session-approvals requires native command review or Codex --network-approval")
	}
	if f.persistentApprovals && !command && !f.webFetchApprovals && !(name == "agy" && f.sessionReadRoot != "") {
		return errors.New("--allow-persistent-approvals requires native command review, AGY --session-read-root or CC --web-fetch-approval")
	}
	if f.outsideSandbox && !command {
		return errors.New("--outside-sandbox-approval requires --command-approval for Codex, --command-root for CC or --native-command and --command-root for AGY")
	}
	return nil
}
