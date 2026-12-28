package daemon

import (
	"context"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

type probeRuntime struct {
	agents.Runtime
	query     session.Read
	reply     protocol.Payload
	decisions int
}

func (*probeRuntime) Capabilities() []string { return []string{"approval.scopes"} }
func (*probeRuntime) Close() error           { return nil }
func (h *probeRuntime) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	h.query = q
	return h.reply, nil
}
func (h *probeRuntime) Decide(context.Context, approval.Decision) error {
	h.decisions++
	return context.DeadlineExceeded
}

func TestReadNegotiatesCodexApprovalKindsIndependently(t *testing.T) {
	h := &probeRuntime{}
	for _, details := range []approval.Details{
		{Operation: "network", Target: "host.test", TargetKind: "host", NetworkProtocol: "https", Negative: "decline"},
		{Operation: "command_file_write", Target: "notes.txt", TargetKind: "file", Content: "echo ok > notes.txt", Negative: "cancel"},
		{Operation: "patch", TargetKind: "changes", Changes: []approval.Change{{Kind: "add", Path: "a.txt"}}, Negative: "decline"},
	} {
		ref := approval.Ref{SessionID: "s", ApprovalID: "a", CallID: "c", TurnID: "t", InstanceID: "i"}
		h.reply = &approval.Request{Ref: ref, HostManaged: true, Details: &details}
		for flags := 0; flags < 16; flags++ {
			q := session.Read{SessionID: "s", IncludeApprovalDetails: flags&1 != 0, IncludeHostLifetime: true,
				IncludeNetwork: flags&2 != 0, IncludeCommandFile: flags&4 != 0, IncludeChanges: flags&8 != 0}
			result := readReply(t.Context(), h, "codex", q)
			if h.query.IncludeNetwork != (q.IncludeApprovalDetails && q.IncludeNetwork) ||
				h.query.IncludeCommandFile != (q.IncludeApprovalDetails && q.IncludeCommandFile) ||
				h.query.IncludeChanges != (q.IncludeApprovalDetails && q.IncludeChanges) {
				t.Fatal("lost client capability", q, h.query)
			}
			want := map[string]bool{"network": h.query.IncludeNetwork, "command_file_write": h.query.IncludeCommandFile, "patch": h.query.IncludeChanges}[details.Operation]
			card, ok := result.(approval.Request)
			if ok != want || ok && (card.Ref != ref || !card.Valid()) {
				t.Fatal("wrong card for reader", q, result)
			}
		}
		if details.Operation != "patch" {
			for _, name := range []string{"cc", "agy"} {
				q := session.Read{SessionID: "s", IncludeApprovalDetails: true, IncludeNetwork: true, IncludeCommandFile: true}
				if _, ok := readReply(t.Context(), h, name, q).(approval.Request); ok || h.query.IncludeNetwork || h.query.IncludeCommandFile {
					t.Fatal("Codex-only request reached", name)
				}
			}
		}
	}
}

func TestPreflightDoesNotConsumeCommandID(t *testing.T) {
	h := &probeRuntime{reply: message.Delta{SessionID: "s", TurnID: "different", State: "running"}}
	db := &stopStore{seen: map[string]bool{}}
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: h}}
	call := func(body protocol.Payload) session.Result {
		t.Helper()
		f := hostRequest{ID: "reuse", Agent: "codex", Body: body}
		return deviceReply(t.Context(), db, repo.Link{}, f, reg).(session.Result)
	}
	target := session.Target{SessionID: "s", TurnID: "t"}
	stop := session.Stop{Target: target, FromList: true}
	if got := call(&stop); got.Code != "stop_unavailable" || !stop.FromList {
		t.Fatal("stale list selection dispatched", got)
	}
	if q := h.query; !q.IncludeQuestion || !q.IncludeHostLifetime || !q.IncludeApprovalDetails ||
		!q.IncludeChanges || !q.IncludeNetwork || !q.IncludeCommandFile || !q.IncludeSessionChoice ||
		!q.IncludeDesktopApproval || !q.IncludeApprovalScopes {
		t.Fatal("incomplete list probe", q)
	}
	ref := approval.Ref{SessionID: "s", ApprovalID: "a", CallID: "c", InstanceID: "i", TurnID: "t"}
	for _, body := range []protocol.Payload{
		&approval.Decision{Ref: ref, Choice: "directory_session"},
		&approval.Decision{Ref: ref, Choice: "invalid"},
		&permission.Set{Mode: "default", SessionID: "s", Revision: "r"},
		&model.Set{SessionID: "s", Model: "test", Revision: "r"},
		&session.History{SessionID: "s", Wake: true},
		&session.Start{Agent: "cc", Project: "p", Text: "test"},
		&question.Answer{Ref: question.Ref{QuestionID: "a", SessionID: "s", TurnID: "t", CallID: "c", InstanceID: "i"},
			Answers: []question.Response{{ID: "a", Selected: []int{1}}}},
		&session.Result{Code: "response"},
	} {
		if got := call(body); got.Code != "not_available" || got.Accepted || len(db.seen) != 0 {
			t.Fatal("preflight consumed or dispatched", body, got)
		}
	}
	action := &approval.Decision{Ref: ref, Choice: "once"}
	if got := call(action); got.Code != "rejected_or_unknown" || h.decisions != 1 || !db.seen["reuse"] {
		t.Fatal("possible delivery not recorded", got)
	}
	if got := call(action); got.Code != "duplicate_or_revoked" || h.decisions != 1 {
		t.Fatal("uncertain approval replayed", got)
	}
}

func TestReadRejectsInvalidHostPayloads(t *testing.T) {
	h := &probeRuntime{}
	ref := approval.Ref{SessionID: "s", ApprovalID: "a", CallID: "c", TurnID: "t", InstanceID: "i"}
	q := session.Read{SessionID: "s", IncludeQuestion: true, IncludeApprovalDetails: true, IncludeSessionChoice: true, IncludeHostLifetime: true}
	for _, bad := range []protocol.Payload{
		nil, (*message.Delta)(nil), (*approval.Request)(nil), (*question.Request)(nil),
		&message.Delta{SessionID: "s", TurnID: "t", State: "running", Offset: -1},
		&session.Result{Accepted: true, Code: "submitted"},
		&session.Page{SessionID: "s", Entries: []session.Entry{}},
		&approval.Request{Ref: ref, HostManaged: true, Details: &approval.Details{Operation: "create", Target: "a.txt", TargetKind: "file", Content: "text", AllowSession: true, Negative: "decline"}},
	} {
		h.reply = bad
		if got, ok := readReply(t.Context(), h, "codex", q).(session.Result); !ok || got.Code != "not_available" || got.Accepted {
			t.Fatalf("unexpected return for %T: %v", bad, got)
		}
	}
}
