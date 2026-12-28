package approval

import (
	"regexp"
	"strings"

	"tapit/protocol/textsafe"
)

// Details describes one operation to display, never a path to execute. The
// adapter keeps the exact local target and checks it again with the live ref.
type Details struct {
	SessionRule      string   `json:"session_rule,omitempty"`
	PersistentRule   string   `json:"persistent_rule,omitempty"`
	PersistentArgv   []string `json:"persistent_argv,omitempty"`
	PersistentScope  string   `json:"persistent_scope,omitempty"`
	OutsideSandbox   bool     `json:"outside_sandbox,omitempty"`
	DirectoryAccess  string   `json:"directory_access,omitempty"`
	SessionDirectory string   `json:"session_directory,omitempty"`
	NetworkProtocol  string   `json:"network_protocol,omitempty"`
	Changes          []Change `json:"changes,omitempty"`
	AllowSession     bool     `json:"allow_session,omitempty"`
	Operation        string   `json:"operation"`
	TargetKind       string   `json:"target_kind"`
	Target           string   `json:"target"`
	Content          string   `json:"content"`
	Negative         string   `json:"negative"`
}

var plainTextFile = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,80}\.(txt|md)$`)

// PlainTextFileName is a single visible basename in the delegated directory.
func PlainTextFileName(name string) bool { return plainTextFile.MatchString(name) }

func (d Details) Valid() bool {
	if d.Scoped() {
		return d.scopedValid()
	}
	if d.SessionDirectory != "" {
		return false
	}
	if d.Operation == "network" {
		return d.networkValid()
	}
	if d.NetworkProtocol != "" {
		return false
	}
	if d.Operation == "patch" || d.Changes != nil {
		return d.patchValid()
	}
	if d.AllowSession && d.Operation != "command" {
		return false
	}
	if strings.TrimSpace(d.Target) == "" || len(d.Target) > 1024 || strings.ContainsAny(d.Target, "/\\") ||
		strings.IndexFunc(d.Target, textsafe.Unsafe) >= 0 || d.Target == "." || d.Target == ".." ||
		d.Negative != "cancel" && d.Negative != "decline" || len(d.Content) > 32768 {
		return false
	}
	if !visibleText(d.Content) {
		return false
	}
	switch d.Operation {
	case "command_file_write":
		return d.TargetKind == "file" && PlainTextFileName(d.Target) && len(d.Content) <= 5000 && strings.TrimSpace(d.Content) != ""
	case "command":
		return d.TargetKind == "project" && strings.TrimSpace(d.Content) != ""
	case "create", "overwrite", "replace":
		return d.TargetKind == "file"
	}
	return false
}
