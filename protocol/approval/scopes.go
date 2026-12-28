package approval

import (
	"path"
	"strings"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

// A scoped card can only be sent whole. The phone sends back a choice and Ref,
// never a directory, prefix, or replacement permission rule.
func (d Details) Scoped() bool {
	switch d.Operation {
	case "directory_read", "directory_write", "read", "web_fetch":
		return true
	}
	return d.DirectoryAccess != "" || d.SessionRule != "" || d.PersistentRule != "" || d.PersistentArgv != nil ||
		d.PersistentScope != "" || d.OutsideSandbox
}

func visibleRule(s string) bool {
	return s != "" && utf8.ValidString(s) && len(s) <= 1024 && strings.TrimSpace(s) == s &&
		strings.IndexFunc(s, textsafe.Unsafe) < 0 && !strings.ContainsAny(s, "\u2028\u2029")
}

func (d Details) scopedValid() bool {
	if d.Changes != nil || (d.Negative != "decline" && d.Negative != "cancel") || !visibleText(d.Content) {
		return false
	}
	if d.PersistentArgv != nil {
		if d.Operation != "command" || d.PersistentRule != "" || d.SessionRule != "" ||
			d.PersistentScope != "user" || len(d.PersistentArgv) == 0 || len(d.PersistentArgv) > 64 {
			return false
		}
		total := 0
		for _, arg := range d.PersistentArgv {
			total += len(arg)
			if !visibleRule(arg) || total > 1024 {
				return false
			}
		}
	} else if d.PersistentRule == "" {
		if d.PersistentScope != "" {
			return false
		}
	} else if !visibleRule(d.PersistentRule) || (d.PersistentScope != "user" && d.PersistentScope != "project") {
		return false
	}
	if d.Operation == "command" {
		if d.SessionRule != "" && (!d.AllowSession || !visibleRule(d.SessionRule)) {
			return false
		}
		// Reuse the normal command and project display validation.
		d.SessionRule, d.PersistentRule, d.PersistentScope, d.OutsideSandbox = "", "", "", false
		d.PersistentArgv = nil
		return d.DirectoryAccess == "" && d.Valid()
	}
	if d.SessionRule != "" || d.OutsideSandbox {
		return false
	}
	if d.Operation == "web_fetch" {
		return !d.AllowSession && d.DirectoryAccess == "" && d.SessionDirectory == "" &&
			d.Content == "" && (d.NetworkProtocol == "https" || d.NetworkProtocol == "http") && d.networkValid() &&
			(d.PersistentRule == "" || d.PersistentScope == "project")
	}
	if d.PersistentRule != "" {
		if d.Operation != "read" || d.PersistentScope != "user" || d.Negative != "decline" {
			return false
		}
	}
	if d.NetworkProtocol != "" {
		return false
	}
	if d.Operation == "directory_read" || d.Operation == "directory_write" {
		return d.TargetKind == "directory" && d.DirectoryAccess == "" && d.SessionDirectory == "" &&
			d.Content == "" && d.AllowSession && d.Negative == "decline" && ValidSessionDirectory(d.Target)
	}
	// File requests name a single direct child, even if an additional,
	// separately confirmed session grant would cover the subtree.
	if d.TargetKind != "file" || d.AllowSession || !ValidSessionDirectory(d.SessionDirectory) ||
		!visibleRule(path.Base(d.Target)) || strings.HasPrefix(path.Base(d.Target), ".") || path.Clean(d.Target) != d.Target || strings.Contains(d.Target, "\\") || d.Target != d.SessionDirectory+"/"+path.Base(d.Target) || len(d.Target) > 1024 {
		return false
	}
	switch d.Operation {
	case "read":
		return d.DirectoryAccess == "read" && d.Content == ""
	case "create", "overwrite", "replace":
		return d.DirectoryAccess == "write"
	}
	return false
}
