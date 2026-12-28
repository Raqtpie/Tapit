package codex

import (
	"context"
	"encoding/json"
	"tapit/protocol/permission"
	"testing"
)

func TestReviewerLabelsAndScope(t *testing.T) {
	for _, v := range []struct {
		reviewer, policy, sandbox, profile, expected string
		editable                                     bool
	}{
		{"user", "on-request", "readOnly", ":read-only", "on-request", true},
		{"auto_review", "on-request", "workspaceWrite", ":workspace", "approve-for-me", true},
		{"guardian_subagent", "on-request", "workspaceWrite", ":workspace", "approve-for-me", true},
		{"user", "never", "dangerFullAccess", ":danger-full-access", "full-access", false},
		{"user", "on-request", "readOnly", "audit", "custom", false},
		{"user", "on-request", "readOnly", "a/path", "custom", false},
		{"another", "on-request", "workspaceWrite", ":workspace", "custom", false},
		{"user", "never", "workspaceWrite", ":workspace", "custom", false},
		{"user", "on-request", "externalSandbox", "custom", "custom", false},
	} {
		raw, _ := json.Marshal(object{"approvalPolicy": v.policy, "approvalsReviewer": v.reviewer, "sandbox": object{"type": v.sandbox}, "activePermissionProfile": object{"id": v.profile}})
		var native nativePermissions
		if json.Unmarshal(raw, &native) != nil {
			t.Fatal("bad fixture")
		}
		s := state{}
		s.policy.note(native.key())
		s.policy.idle = true
		a := s.permissionView(tid, true)
		if !a.Valid() || a.Mode != v.expected || v.editable != (len(a.Choices) == 2) || len(s.permissionView(tid, false).Choices) > 0 {
			t.Fatalf("unexpected view %+v", a)
		}
		if v.profile == "audit" && a.Profile != "audit" || v.profile == "a/path" && a.Profile != "" {
			t.Fatal("custom profile label mismatch")
		}
		s.status = "running"
		if len(s.permissionView(tid, true).Choices) > 0 {
			t.Fatal("running")
		}
		s.status = "completed"
		s.pending = []*request{{}}
		if len(s.permissionView(tid, true).Choices) > 0 {
			t.Fatal("pending")
		}
	}
}
func TestPermissionChangeInvalidatesStaleVersion(t *testing.T) {
	c, s := example(t)
	change := func(id, review string) {
		sendEvent(c, "thread/settings/updated", object{"threadId": id, "threadSettings": object{"approvalPolicy": "on-request", "approvalsReviewer": review, "sandboxPolicy": object{"type": "workspaceWrite"}, "activePermissionProfile": object{"id": ":workspace"}}}, "")
	}
	change(tid, "user")
	a := s.policy.revision
	change(foreign, "auto_review")
	change(tid, "user")
	if a == "" || s.policy.revision != a {
		t.Fatal("unrelated or duplicate update")
	}
	change(tid, "auto_review")
	b := s.policy.revision
	if b == a || s.policy.mode != "approve-for-me" {
		t.Fatal("reviewer not updated")
	}
	change(tid, "user")
	if s.policy.revision == a || s.policy.revision == b {
		t.Fatal("ABA reused stale revision")
	}
	q := permission.Set{SessionID: prefix + tid, Mode: "approve-for-me", Revision: s.policy.revision}
	if _, err := c.SetPermissions(context.Background(), q); err == nil {
		t.Fatal("ungranted update")
	}
	c.cfg.PermissionSwitch = true
	for _, m := range []string{"full-access", "bypassPermissions", "custom", "plan", "never"} {
		q.Mode = m
		if _, err := c.SetPermissions(context.Background(), q); err == nil {
			t.Fatal("unsupported mode")
		}
	}
}

func TestLegacySandboxRequiresExactShapeAndExplicitNull(t *testing.T) {
	// Omitted metadata from an older host is not evidence of a legacy policy.
	access := profileAccess{readOnly: true, workspace: true, full: true, user: true, auto: true}
	check := func(active, sandbox string, profiles profileAccess) (permissionKey, []string) {
		t.Helper()
		host := nativePermissions{ActivePermissionProfile: json.RawMessage(active), Sandbox: json.RawMessage(sandbox), ApprovalsReviewer: "user", ApprovalPolicy: json.RawMessage(`"on-request"`)}
		if active == "" {
			host.ActivePermissionProfile = nil
		}
		s := state{policy: permissionState{profiles: profiles, idle: true}}
		s.policy.noteSettings(host)
		event := host
		event.SandboxPolicy, event.Sandbox = event.Sandbox, nil
		if event.key() != s.policy.permissionKey {
			t.Fatal("event and resume disagree")
		}
		return s.policy.permissionKey, s.permissionView(tid, true).Choices
	}
	const readOnly = `{"type":"readOnly","networkAccess":false}`
	const workspace = `{"networkAccess":false,"writableRoots":[],"type":"workspaceWrite","excludeSlashTmp":false,"excludeTmpdirEnvVar":false}`
	for profile, raw := range map[string]string{readOnlyProfile: readOnly, workspaceProfile: workspace} {
		key, choices := check("null", raw, access)
		if !key.legacy || key.profile != profile || len(choices) != 3 {
			t.Fatalf("legacy %s not recognized", profile)
		}
		named, choices := check(`{"id":"`+profile+`","extends":null}`, raw, access)
		if named == key || named.legacy || len(choices) != 3 {
			t.Fatal("named and legacy profiles conflated")
		}
		_, choices = check("null", raw, profileAccess{})
		if len(choices) != 0 {
			t.Fatal("unconfirmed policy enabled changes")
		}
		_, choices = check("null", raw, profileAccess{readOnly: true, workspace: true, user: true})
		if len(choices) != 1 || choices[0] != "on-request" {
			t.Fatal("managed reviewer constraint ignored")
		}
	}
	for _, v := range []struct{ active, sandbox string }{
		{"", readOnly},
		{`{}`, readOnly},
		{`{"id":""}`, readOnly},
		{`{"id":"audit","extends":":read-only"}`, readOnly},
		{`{"id":"my-workspace"}`, workspace},
		{"null", `{"type":"readOnly"}`},
		{"null", `{"type":"readOnly","networkAccess":null}`},
		{"null", `{"type":"readOnly","networkAccess":true}`},
		{"null", `{"type":"readOnly","networkAccess":false,"extension":false}`},
		{"null", `{"type":"workspaceWrite","writableRoots":["extra"],"networkAccess":false,"excludeTmpdirEnvVar":false,"excludeSlashTmp":false}`},
		{"null", `{"type":"workspaceWrite","writableRoots":[],"networkAccess":false,"excludeTmpdirEnvVar":true,"excludeSlashTmp":false}`},
		{"null", `{"type":"workspaceWrite","writableRoots":[],"networkAccess":false,"excludeTmpdirEnvVar":false}`},
		{"null", `{"type":"workspaceWrite","writableRoots":null,"networkAccess":false,"excludeTmpdirEnvVar":false,"excludeSlashTmp":false}`},
		{"null", `{"type":"dangerFullAccess"}`},
	} {
		if key, choices := check(v.active, v.sandbox, access); key.legacy || len(choices) != 0 {
			t.Fatalf("edited ambiguous sandbox %s %s", v.active, v.sandbox)
		}
	}
}
