package daemon

import (
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestApprovalScopeNegotiation(t *testing.T) {
	ref := approval.Ref{SessionID: "s", TurnID: "t", CallID: "c", ApprovalID: "a", InstanceID: "i"}
	render := func(name string, v session.Read, p approval.Request, caps ...string) (approval.Request, bool) {
		t.Helper()
		h := &expiryRuntime{caps: caps, next: p}
		v.SessionID = ref.SessionID
		reg := agents.Registry{expiryAdapter{name: name, runtime: h}}
		reply := deviceReply(t.Context(), nil, repo.Link{}, hostRequest{ID: "read", Agent: name, Body: &v}, reg)
		result, _ := negotiatedReadResult(t, v, reply)
		card, ok := result.(*approval.Request)
		if !ok {
			return approval.Request{}, false
		}
		return *card, true
	}
	full := session.Read{IncludeApprovalDetails: true, IncludeHostLifetime: true, IncludeApprovalScopes: true, IncludeCommandFile: true}
	ask := approval.Request{Ref: ref, HostManaged: true, Details: &approval.Details{
		Operation: "create", TargetKind: "file", Target: "/tmp/example/sample.txt", Negative: "decline", Content: "example", SessionDirectory: "/tmp/example", DirectoryAccess: "write",
	}}
	for _, tc := range []struct {
		name    string
		read    session.Read
		caps    []string
		enabled bool
	}{
		{"agy", full, []string{"approval.scopes"}, true},
		{"agy", full, nil, false},
		{"cc", full, []string{"approval.scopes"}, true},
		{"codex", full, []string{"approval.scopes"}, false},
		{"agy", session.Read{IncludeApprovalDetails: true}, []string{"approval.scopes"}, false},
		{"agy", session.Read{IncludeApprovalDetails: true, IncludeHostLifetime: true}, []string{"approval.scopes"}, false},
	} {
		card, ok := render(tc.name, tc.read, ask, tc.caps...)
		if ok != tc.enabled || ok && (card.Details == nil || card.Details.SessionDirectory != "/tmp/example" || card.Details.AllowSession) {
			t.Fatal("directory option", tc, card)
		}
	}
	for _, s := range []string{"/", "/etc", "relative", "/tmp/a/.secret", "/tmp/a/..", "/tmp/name/", "/tmp/name\n", "/tmp/ bad", "/tmp/bad\u202e"} {
		ask.Details.SessionDirectory = s
		ask.Details.Target = s + "/sample.txt"
		if _, ok := render("agy", full, ask, "approval.scopes"); ok {
			t.Fatal("invalid directory", s)
		}
	}
	cmd := approval.Request{Ref: ref, HostManaged: true, Details: &approval.Details{Operation: "command_file_write", Target: "file.txt", TargetKind: "file", Content: "echo ok > file.txt", Negative: "cancel"}}
	if c, ok := render("codex", full, cmd, "approval.command-file"); !ok || c.Details.AllowSession || c.Details.Operation != "command_file_write" {
		t.Fatal("missing file grant")
	}
	for _, agent := range []string{"cc", "agy", "codex"} {
		if _, ok := render(agent, session.Read{IncludeApprovalDetails: true}, cmd); ok {
			t.Fatal("unexpected file offer", agent)
		}
		if agent != "codex" {
			if _, ok := render(agent, full, cmd, "approval.command-file"); ok {
				t.Fatal("foreign card")
			}
		}
	}
}
