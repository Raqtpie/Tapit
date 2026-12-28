package agy

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestDirectoryScopeRequiresIndependentLiteralRoot(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agent, home := filepath.Join(base, ".gemini"), filepath.Join(base, "tapit")
	mk := func(name string) string {
		t.Helper()
		p := filepath.Join(base, name)
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	root, child, other := mk("files"), mk("files/child"), mk("other")
	mk("tapit/agy")
	alias := filepath.Join(base, "link")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	a := Adapter{Home: home, General: true, SessionWriteRoot: root}
	_, scope, err := a.installScope(t.Context(), agent)
	if err != nil || scope.SessionWriteRoot != root || scope.SessionWriteIdentity == "" ||
		scope.EditRoot != "" || scope.CommandRoot != "" || scope.PermissionSwitch {
		t.Fatal("directory-only scope", err)
	}
	for _, dir := range []string{"/", base, home, mk("tapit/sub"), ".", "relative", alias, root + "/.",
		root + "/", root + "/../files", "/" + root, filepath.Join(base, "missing"), mk(".hidden"), mk("end."),
		mk("rule)"), mk("glob*"), mk("a?"), mk("[ab]"), mk("a:b"), mk("a\u200bb"), mk(" spaced")} {
		a.SessionWriteRoot = dir
		if _, _, err := a.installScope(t.Context(), agent); err == nil {
			t.Fatalf("unsafe permission pattern %q", dir)
		}
	}
	for _, pair := range [][2]string{{root, root}, {root, child}, {child, root}, {root, alias}} {
		for _, edit := range []bool{true, false} {
			a.SessionWriteRoot, a.WriteRoot, a.EditRoot = pair[0], "", ""
			if edit {
				a.EditRoot = pair[1]
			} else {
				a.WriteRoot = pair[1]
			}
			if _, _, err := a.installScope(t.Context(), agent); err == nil {
				t.Fatal("directory can override an existing gate", pair)
			}
		}
	}
	a.SessionWriteRoot, a.WriteRoot, a.EditRoot = root, other, other
	if _, _, err := a.installScope(t.Context(), agent); err != nil {
		t.Fatal("disjoint scopes should coexist", err)
	}
}

func TestNativeDirectoryReadScopeAndNegotiation(t *testing.T) {
	const root = "/private/tmp/fixtures"
	c := Client{sessionID: "s", SessionWriteRoot: root}
	if !slices.Contains(c.Capabilities(), "approval.scopes") ||
		!slices.Contains(c.Capabilities(), "approval.decision") || c.WriteEnabled || c.EditEnabled {
		t.Fatal("capabilities")
	}
	d := approval.Details{Operation: "create", TargetKind: "file", Target: root + "/blank52.txt", Negative: "decline",
		SessionDirectory: root, DirectoryAccess: "write"}
	r := reply{}
	r.Data.Approval = &approval.Request{Ref: approval.Ref{SessionID: "s", TurnID: "6", CallID: "c", InstanceID: "i", ApprovalID: "a"}, HostManaged: true, Details: &d}
	for _, managed := range []bool{false, true} {
		for _, supported := range []bool{false, true} {
			body := session.Read{SessionID: "s", IncludeHostLifetime: managed, IncludeApprovalScopes: supported}
			got, e := c.readPayload(body, r)
			if (e == nil) != (managed && supported) || e == nil && got != r.Data.Approval {
				t.Fatal("missing negotiated directory/lifetime", e)
			}
		}
	}
	read := session.Read{SessionID: "s", IncludeHostLifetime: true, IncludeApprovalScopes: true}
	reject := func() {
		t.Helper()
		if _, err := c.readPayload(read, r); err == nil {
			t.Fatal("accepted wrong directory, operation or protocol")
		}
	}
	for _, bad := range []func(*approval.Details){
		func(v *approval.Details) { v.Operation = "overwrite" },
		func(v *approval.Details) { v.SessionDirectory = "" },
		func(v *approval.Details) { v.SessionDirectory += "-other"; v.Target = v.SessionDirectory + "/file.txt" },
		func(v *approval.Details) { v.Target = root + "/a/b.txt" },
		func(v *approval.Details) { v.Target = root + "/source.go" },
		func(v *approval.Details) { v.Target = root + "/.hidden.txt" },
		func(v *approval.Details) { v.Content = strings.Repeat("x", 4097) },
		func(v *approval.Details) { v.DirectoryAccess = "read" },
	} {
		candidate := d
		bad(&candidate)
		r.Data.Approval.Details = &candidate
		reject()
	}
	r.Data.Approval.Details = &d
	r.Data.Approval.HostManaged = false
	r.Data.Approval.ExpiresAtMS = time.Now().Add(time.Hour).UnixMilli()
	reject()
	r.Data.Approval.HostManaged = true
	r.Data.Approval.ExpiresAtMS = 0
	c.SessionWriteRoot = ""
	c.WriteEnabled = true
	if slices.Contains(c.Capabilities(), "approval.scopes") {
		t.Fatal("one-file write grant promoted to directory")
	}
	reject()
	if err := c.Decide(t.Context(), approval.Decision{Ref: r.Data.Approval.Ref, Choice: "directory_session"}); err != agents.ErrApprovalUnavailable {
		t.Fatal("ungranted directory decision permitted", err)
	}
}
