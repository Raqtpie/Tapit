package daemon

import (
	"slices"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestScopedCardNeverDowngrades(t *testing.T) {
	ref := approval.Ref{SessionID: "s", TurnID: "t", CallID: "c", InstanceID: "i", ApprovalID: "a"}
	full := session.Read{SessionID: "s", Step: -1, IncludeApprovalDetails: true, IncludeHostLifetime: true, IncludeApprovalScopes: true, IncludeSessionChoice: true}
	for _, tc := range []struct {
		name  string
		d     approval.Details
		other string
	}{
		{"cc", approval.Details{Operation: "command", TargetKind: "project", Target: "Lab", Content: "echo ok", AllowSession: true, SessionRule: "Bash(echo ok)", PersistentRule: "Bash(echo ok)", PersistentScope: "project"}, "codex"},
		{"cc", approval.Details{Operation: "web_fetch", TargetKind: "host", Target: "example.test", NetworkProtocol: "https"}, "agy"},
		{"codex", approval.Details{Operation: "directory_read", TargetKind: "directory", Target: "/tmp/dir", AllowSession: true}, "agy"},
		{"codex", approval.Details{Operation: "command", TargetKind: "project", Target: "Lab", Content: "echo ok", OutsideSandbox: true, PersistentArgv: []string{"echo", "ok"}, PersistentScope: "user"}, "cc"},
		{"agy", approval.Details{Operation: "read", TargetKind: "file", Target: "/tmp/dir/a.txt", SessionDirectory: "/tmp/dir", DirectoryAccess: "read"}, "codex"},
	} {
		tc.d.Negative = "decline"
		card := approval.Request{Ref: ref, Details: &tc.d, HostManaged: true}
		host := &expiryRuntime{next: &card}
		render := func(name string, req session.Read, want bool) {
			t.Helper()
			reg := agents.Registry{expiryAdapter{name: name, runtime: host}}
			reply := deviceReply(t.Context(), nil, repo.Link{}, hostRequest{ID: "read", Agent: name, Body: &req}, reg)
			result, raw := negotiatedReadResult(t, req, reply)
			got, ok := result.(*approval.Request)
			if want != ok || ok && (!got.HostManaged || got.Ref != ref || got.Details == nil || !agents.ApprovalScopeMatches(name, *got.Details)) {
				t.Fatalf("%s/%s: want card=%t, got %s", name, tc.d.Operation, want, raw)
			}
		}
		render(tc.name, full, false)
		host.caps = []string{"approval.scopes", "approval.decision"}
		render(tc.name, full, true)
		render(tc.other, full, false)
		limited := full
		limited.IncludeApprovalScopes = false
		render(tc.name, limited, false)
		limited = full
		limited.IncludeHostLifetime = false
		render(tc.name, limited, false)
		limited = full
		limited.IncludeApprovalDetails = false
		render(tc.name, limited, false)
		limited = full
		limited.IncludeSessionChoice = false
		render(tc.name, limited, !tc.d.AllowSession)
		render(tc.name, full, true)
	}
}

func TestNativeApprovalRoutes(t *testing.T) {
	for _, name := range []string{"cc", "agy", "codex"} {
		h := &expiryRuntime{caps: []string{"approval.decision"}}
		if approvalChoiceEnabled(h, name, "persistent") || approvalChoiceEnabled(h, name, "directory_session") || approvalChoiceEnabled(h, name, "session") != (name == "codex") {
			t.Fatal("limited route", name)
		}
		h.caps = append(h.caps, "approval.scopes")
		reg := agents.Registry{expiryAdapter{name: name, runtime: h}}
		caps := snapshot(t.Context(), reg).Agents[0].Capabilities
		if !slices.Contains(caps, "approval.session-choice") || !slices.Contains(caps, "approval.scopes") || !slices.Contains(caps, "approval.host-lifetime") ||
			!approvalChoiceEnabled(h, name, "persistent") || !approvalChoiceEnabled(h, name, "session") ||
			approvalChoiceEnabled(h, name, "directory_session") != (name != "codex") || approvalChoiceEnabled(h, name, "arbitrary") {
			t.Fatal("scoped route", name)
		}
	}
}
