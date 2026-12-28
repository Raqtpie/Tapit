package agents

import (
	"strings"
	"tapit/protocol/approval"
	"testing"
)

func TestScopedOffers(t *testing.T) {
	dir := "/private/tmp/Tapit"
	tests := []struct {
		agent string
		card  approval.Details
	}{
		{"cc", approval.Details{Operation: "command", TargetKind: "project", Target: "Work", Content: "touch sample.txt", AllowSession: true, SessionRule: "Bash(touch sample.txt)", PersistentRule: "Bash(touch sample.txt)", PersistentScope: "project"}},
		{"cc", approval.Details{Operation: "web_fetch", TargetKind: "host", Target: "example.test", NetworkProtocol: "https", PersistentRule: "WebFetch(domain:example.test)", PersistentScope: "project"}},
		{"cc", approval.Details{Operation: "replace", TargetKind: "file", Target: dir + "/file.md", Content: "diff", SessionDirectory: dir, DirectoryAccess: "write"}},
		{"agy", approval.Details{Operation: "command", TargetKind: "project", Target: "Work", Content: "echo test", SessionRule: "echo", AllowSession: true, OutsideSandbox: true}},
		{"agy", approval.Details{Operation: "read", TargetKind: "file", Target: dir + "/file.txt", SessionDirectory: dir, DirectoryAccess: "read"}},
		{"agy", approval.Details{Operation: "create", TargetKind: "file", Target: dir + "/代码.go", Content: "fixture", SessionDirectory: dir, DirectoryAccess: "write"}},
		{"codex", approval.Details{Operation: "command", TargetKind: "project", Target: "Work", Content: "echo test", PersistentArgv: []string{"echo", "test"}, PersistentScope: "user", OutsideSandbox: true}},
		{"codex", approval.Details{Operation: "directory_read", TargetKind: "directory", Target: dir, AllowSession: true}},
		{"codex", approval.Details{Operation: "directory_write", TargetKind: "directory", Target: dir, AllowSession: true}},
	}
	for _, tc := range tests {
		d := tc.card
		d.Negative = "decline"
		r := approval.Request{Ref: approval.Ref{ApprovalID: "a", SessionID: "s", InstanceID: "i", TurnID: "t", CallID: "c"}, Details: &d, HostManaged: true}
		if !ApprovalScopeMatches(tc.agent, d) || !r.Valid() {
			t.Fatalf("lost %s offer: %+v", tc.agent, d)
		}
		r.HostManaged = false
		r.ExpiresAtMS = 1
		if r.Valid() {
			t.Error("non-native scope offered")
		}
		d.Changes = []approval.Change{}
		if d.Valid() {
			t.Error("combined unrelated access with patch")
		}
	}
}

func TestSavedReadIsOneLiteralAGYFile(t *testing.T) {
	const root = "/private/tmp/read"
	d := approval.Details{Operation: "read", TargetKind: "file", Negative: "decline", SessionDirectory: root,
		DirectoryAccess: "read", Target: root + "/item.txt", PersistentRule: "read_file(" + root + "/item.txt)", PersistentScope: "user"}
	if !ApprovalScopeMatches("agy", d) || ApprovalScopeMatches("cc", d) || ApprovalScopeMatches("codex", d) {
		t.Fatal("wrong agent for saved read")
	}
	for _, mutate := range []func(*approval.Details){
		func(v *approval.Details) { v.PersistentScope = "project" },
		func(v *approval.Details) { v.PersistentRule = "read_file(" + root + ")" },
		func(v *approval.Details) { v.PersistentRule = "read_file(" + root + "/other.txt)" },
		func(v *approval.Details) { v.PersistentRule = "write_file(" + v.Target + ")" },
		func(v *approval.Details) { v.DirectoryAccess = "write"; v.Operation = "create" },
		func(v *approval.Details) { v.Negative = "cancel" },
		func(v *approval.Details) { v.Content = "extra" },
		func(v *approval.Details) {
			v.SessionDirectory += "/wild*"
			v.Target = v.SessionDirectory + "/item.txt"
			v.PersistentRule = "read_file(" + v.Target + ")"
		},
		func(v *approval.Details) {
			v.Target = root + "/source.go"
			v.PersistentRule = "read_file(" + v.Target + ")"
		},
	} {
		invalid := d
		mutate(&invalid)
		if ApprovalScopeMatches("agy", invalid) {
			t.Errorf("accepted mismatched saved read: %+v", invalid)
		}
	}
}

func TestScopeMismatch(t *testing.T) {
	d := approval.Details{Operation: "command", TargetKind: "project", Target: "Work", Content: "echo test", Negative: "decline", PersistentScope: "user"}
	for _, s := range []string{"", "[]", "echo", `[""]`, `["echo","\u202e"]`, `["echo\n"]`, `["echo"," foo"]`, `["echo",1]`, `["` + strings.Repeat("a", 1021) + `"]`} {
		d.PersistentRule = s
		if ApprovalScopeMatches("codex", d) {
			t.Errorf("unexpected prefix %q", s)
		}
	}
	d.PersistentRule = "Bash(echo test)"
	if ApprovalScopeMatches("cc", d) {
		t.Fatal("project rule presented as user rule")
	}
	d.PersistentScope = "project"
	d.PersistentRule = "Bash(echo other)"
	if ApprovalScopeMatches("cc", d) {
		t.Fatal("mismatched command")
	}
	d = approval.Details{Operation: "read", TargetKind: "file", Negative: "decline", SessionDirectory: "/tmp/project", DirectoryAccess: "read"}
	for _, target := range []string{"file.txt", "/tmp/projectX/file.txt", "/tmp/project/../file.txt", "/tmp/project//file.md", "/tmp/project/.x", "/tmp/project/s/file.txt"} {
		d.Target = target
		if d.Valid() {
			t.Errorf("unbound target %q", target)
		}
	}
	d.Target = "/tmp/project/a.txt"
	d.DirectoryAccess = "write"
	if d.Valid() {
		t.Fatal("write on read request")
	}
	d = approval.Details{Operation: "web_fetch", TargetKind: "host", Target: "example.test", NetworkProtocol: "https", PersistentRule: "WebFetch(domain:other.test)", PersistentScope: "project", Negative: "decline"}
	if ApprovalScopeMatches("cc", d) {
		t.Fatal("unrelated web domain")
	}
}
