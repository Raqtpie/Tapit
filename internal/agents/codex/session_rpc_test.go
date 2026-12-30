package codex

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

// The fixture owns a private temporary socket. Tests control notifications,
// request order and delayed replies without starting an installed App Server.
type fixtureCall struct {
	packet
	send func(object)
}

func (r fixtureCall) reply(value any) {
	r.send(object{"id": r.ID, "result": value})
}

type sessionFixture struct {
	t       *testing.T
	client  *client
	project project
	calls   chan fixtureCall
}

func (f *sessionFixture) next(method string) fixtureCall {
	f.t.Helper()
	select {
	case req := <-f.calls:
		if req.Method != method {
			f.t.Fatalf("got %q, want %q", req.Method, method)
		}
		return req
	case <-time.After(2 * time.Second):
		f.t.Fatalf("no %s RPC", method)
		return fixtureCall{}
	}
}

func (f *sessionFixture) row(id string) thread {
	return thread{ID: id, Cwd: f.project.Dir, ProjectID: f.project.Native, Status: runtimeStatus{Type: "idle"}}
}

func newSessionFixture(t *testing.T) *sessionFixture {
	t.Helper()
	return newSessionFixtureWithCatalog(t, false)
}

func newSessionFixtureWithCatalog(t *testing.T, manual bool) *sessionFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a private Unix socket fixture")
	}
	root, err := os.MkdirTemp("/tmp", "tapit-srpc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	dir, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	f := &sessionFixture{t: t, project: project{ID: "p", Native: "native", Dir: dir, Name: "Local fixture"}, calls: make(chan fixtureCall, 12)}
	path := filepath.Join(dir, "app.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workers.Add(1)
		defer workers.Done()
		ws, e := websocket.Accept(w, r, nil)
		if e != nil {
			return
		}
		defer ws.CloseNow()
		send := func(v object) {
			b, e := json.Marshal(v)
			if e != nil {
				t.Error(e)
				return
			}
			if e = ws.Write(r.Context(), websocket.MessageText, b); e != nil {
				t.Error(e)
			}
		}
		for {
			_, raw, e := ws.Read(r.Context())
			if e != nil {
				return
			}
			var req packet
			if json.Unmarshal(raw, &req) != nil {
				t.Error("bad RPC")
				return
			}
			call := fixtureCall{req, send}
			switch req.Method {
			case "initialize":
				call.reply(object{})
			case "initialized":
				continue
			case "thread/list":
				if !manual {
					call.reply(object{"data": []thread{f.row(tid), f.row(foreign)}})
					continue
				}
				fallthrough
			default:
				select {
				case f.calls <- call:
				case <-t.Context().Done():
					return
				}
			}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close(); workers.Wait() })
	f.client, err = dial(t.Context(), settings{Socket: path, Projects: []project{f.project}, Commands: true, PermissionSwitch: true, EditRoot: dir, WriteRoot: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.client.shutdown)
	return f
}

func TestIndependentThreadOperations(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.bind(f.project, tid)
	c.bind(f.project, foreign)
	ctx := t.Context()
	history := make(chan error, 1)
	go func() { _, err := c.History(ctx, session.History{SessionID: prefix + tid}); history <- err }()
	slow := f.next("thread/turns/list")
	// Calls to the same ID remain serialized even while events can enter.
	blocked, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	if err := c.Send(blocked, message.Send{SessionID: prefix + tid, Text: "cancelled"}); err == nil || blocked.Err() == nil {
		t.Fatal("a cancelled waiter entered the busy thread")
	}
	sent := make(chan error, 1)
	go func() { sent <- c.Send(ctx, message.Send{SessionID: prefix + foreign, Text: "separate thread"}) }()
	fast := f.next("turn/start")
	var q struct{ ThreadID string }
	if json.Unmarshal(fast.Params, &q) != nil || q.ThreadID != foreign {
		t.Fatal("wrong thread")
	}
	fast.reply(object{"turn": turn{ID: "other", Status: "inProgress"}})
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
	slow.reply(object{"data": []turn{{ID: "first", Status: "completed"}}})
	if err := <-history; err != nil {
		t.Fatal(err)
	}
	if len(c.sessions.byID) != 0 {
		t.Fatal("per-thread locks leaked")
	}
}

func TestPredictionNotificationOnSubscribedConnection(t *testing.T) {
	f := newSessionFixture(t)
	ctx, c := t.Context(), f.client
	offer := protocol.HostOffer(append(c.Capabilities(), "agent.route")).ForAgent("codex")
	q, ok := (protocol.SessionRead{SessionID: prefix + tid, Step: -1}).HostRequest(offer)
	if !ok || !q.IncludePromptSuggestion {
		t.Fatal("missing prompt suggestion negotiation")
	}
	attached := make(chan error, 1)
	go func() { _, err := c.attach(ctx, tid); attached <- err }()
	f.next("thread/resume").reply(object{"thread": f.row(tid)})
	history := f.next("thread/turns/list")
	history.reply(page[turn]{Data: []turn{{ID: "round", Status: "completed"}}})
	if err := <-attached; err != nil {
		t.Fatal(err)
	}

	check := func(want string) {
		t.Helper()
		// A catalog reply on the same socket orders the preceding frames
		// before Read, even when membership would normally be cached.
		if _, err := c.validateRoot(ctx, tid); err != nil {
			t.Fatal(err)
		}
		v, err := c.Read(ctx, q)
		reply, ok := protocol.HostReply(q, v, offer)
		if err != nil || !ok {
			t.Fatal("session read failed")
		}
		wire, err := (protocol.Frame{ID: "reply", ReplyTo: "read", Body: reply}).Encode()
		if err != nil {
			t.Fatal(err)
		}
		frame, err := protocol.Decode(wire)
		received, ok := protocol.ClientReply(q, frame.Body, offer)
		d, delta := received.(*message.Delta)
		if err != nil || !ok || !delta || d.TurnID != "round" || d.PromptSuggestion != want || d.Text != "" {
			t.Fatal("unexpected prompt suggestion or reply text")
		}
	}
	// Neither provisional text nor a result addressed to another RPC is
	// a prediction notification, even with the same source turn.
	history.send(object{"method": "thread/sample/textDelta", "params": object{"requestId": "other", "delta": "draft"}})
	history.send(object{"id": "other", "result": object{"responseId": "r", "sourceTurnId": "round", "text": "candidate"}})
	params := object{"threadId": tid, "sourceTurnId": "round", "result": object{"type": "completed", "text": "fixture"}}
	history.send(object{"id": "request", "method": "thread/prediction/updated", "params": params})
	check("")
	history.send(object{"method": "thread/prediction/updated", "params": params})
	check("fixture")
	history.send(object{"method": "account/updated", "params": object{}})
	check("")
	if len(f.calls) != 0 {
		t.Fatal("unexpected outbound request")
	}
}

func TestChangedApprovalStillAllowsDecline(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	s := c.bind(f.project, tid)
	s.syncTurn(turn{ID: "active", Status: "inProgress"})
	file := filepath.Join(f.project.Dir, "review.go")
	if err := os.WriteFile(file, []byte("package before\n"), 0600); err != nil {
		t.Fatal(err)
	}
	v := object{"threadId": tid, "turnId": "active", "itemId": "edit", "changes": []any{object{"path": "review.go", "kind": object{"type": "update"}, "diff": "@@ -1 +1 @@\n-package before\n+package approved\n"}}}
	sendEvent(c, "item/fileChange/patchUpdated", v, "")
	sendEvent(c, "item/fileChange/requestApproval", object{"threadId": tid, "turnId": "active", "itemId": "edit"}, "73")
	query := session.Read{SessionID: prefix + tid, IncludeChanges: true}
	read := func() approval.Request {
		raw, err := c.Read(t.Context(), query)
		card, ok := raw.(approval.Request)
		if !ok || err != nil || !card.Valid() {
			t.Fatalf("no approval: %T %v", raw, err)
		}
		return card
	}
	ref := read().Ref
	if err := os.WriteFile(file, []byte("package elsewhere\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Decide(t.Context(), approval.Decision{Ref: ref, Choice: "once"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("approved stale file", err)
	}
	if read().Ref != ref {
		t.Fatal("failed validation consumed the original card")
	}
	deny := approval.Decision{Ref: ref, Choice: "deny"}
	if err := c.Decide(t.Context(), deny); err != nil {
		t.Fatal("decline was locked out", err)
	}
	native := f.next("")
	if string(native.ID) != "73" || string(native.Result) != `{"decision":"decline"}` {
		t.Fatalf("unexpected host response %s", native.Result)
	}
	if err := c.Decide(t.Context(), deny); !errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("duplicate decline", err)
	}
}

func TestReviewerAliasOnSettingsReadback(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	s := c.bind(f.project, tid)
	resume := func(reviewer string) object {
		return object{"thread": f.row(tid), "approvalPolicy": "on-request", "approvalsReviewer": reviewer, "sandbox": object{"type": "workspaceWrite"}, "activePermissionProfile": object{"id": workspaceProfile}}
	}
	var seed nativePermissions
	b, _ := json.Marshal(resume("user"))
	if err := json.Unmarshal(b, &seed); err != nil {
		t.Fatal(err)
	}
	s.policy.noteSettings(seed)
	s.policy.idle = true
	set := permission.Set{SessionID: prefix + tid, Mode: "approve-for-me", Revision: s.policy.revision}
	result := make(chan error, 1)
	go func() {
		now, err := c.SetPermissions(t.Context(), set)
		if err == nil && (!now.Valid() || now.Mode != set.Mode || now.Revision == set.Revision) {
			err = errors.New("incorrect permission snapshot")
		}
		result <- err
	}()
	f.next("thread/resume").reply(resume("user"))
	update := f.next("thread/settings/update")
	var fields object
	if json.Unmarshal(update.Params, &fields) != nil || len(fields) != 2 || fields["approvalsReviewer"] != "auto_review" || fields["threadId"] != tid {
		t.Fatal("unexpected update", fields)
	}
	update.reply(object{})
	f.next("thread/resume").reply(resume("guardian_subagent"))
	if err := <-result; err != nil {
		t.Fatal("aliased readback rejected", err)
	}
}

func TestAbsentRequirementsAndManagedReviewerAliases(t *testing.T) {
	f := newSessionFixture(t)
	for _, tc := range []struct {
		name       string
		response   any
		user, auto bool
	}{
		{"omitted", object{}, true, true},
		{"null", object{"requirements": nil}, true, true},
		{"empty", object{"requirements": object{}}, true, true},
		{"alias", object{"requirements": object{"allowedApprovalsReviewers": []string{"guardian_subagent"}}}, false, true},
		{"explicit none", object{"requirements": object{"allowedApprovalsReviewers": []string{}}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := make(chan profileAccess, 1)
			go func() { result <- f.client.allowedProfiles(t.Context(), f.project.Dir) }()
			f.next("configRequirements/read").reply(tc.response)
			f.next("permissionProfile/list").reply(object{"data": []any{object{"id": workspaceProfile, "allowed": true}, object{"id": readOnlyProfile, "allowed": false}}})
			p := <-result
			if p.user != tc.user || p.auto != tc.auto || !p.workspace || p.readOnly || p.full {
				t.Fatalf("unexpected profile access %+v", p)
			}
		})
	}
	for _, bad := range []any{nil, object{"requirements": "invalid"}, object{"requirements": object{"allowedApprovalPolicies": false}}} {
		result := make(chan profileAccess, 1)
		go func() { result <- f.client.allowedProfiles(t.Context(), f.project.Dir) }()
		f.next("configRequirements/read").reply(bad)
		if p := <-result; p != (profileAccess{}) {
			t.Fatal("malformed requirements enabled a profile")
		}
	}
}

func TestReplayedApprovalRestoresOnlyMatchingTurn(t *testing.T) {
	for _, scenario := range []string{"history", "updated", "terminal", "new-turn", "completed-during-replay"} {
		t.Run(scenario, func(t *testing.T) {
			f := newSessionFixture(t)
			c := f.client
			change := func(content string) item {
				i := item{ID: "file", Type: "fileChange", Changes: []fileChange{{Path: "new.go", Diff: content}}}
				i.Changes[0].Kind.Type = "add"
				return i
			}
			history := turn{ID: "current", Status: "inProgress", Items: []item{{ID: "text", Type: "agentMessage", Text: "from history"}, change("newest")}}
			snapshot := turn{ID: "current", Status: "inProgress", Items: []item{change("old resume snapshot")}}
			query := session.Read{SessionID: prefix + tid, IncludeChanges: true}
			answer := make(chan any, 1)
			go func() {
				reply, e := c.Read(t.Context(), query)
				if e != nil {
					answer <- e
					return
				}
				answer <- reply
			}()
			resume := f.next("thread/resume")
			params := object{"threadId": tid, "turnId": "current", "itemId": "file"}
			resume.send(object{"id": 74, "method": "item/fileChange/requestApproval", "params": params})
			resume.reply(threadResult{Thread: f.row(tid), InitialTurnsPage: page[turn]{Data: []turn{snapshot}}})
			list := f.next("thread/turns/list")
			want := "newest"
			switch scenario {
			case "updated":
				want = "live notification"
				params["changes"] = change(want).Changes
				list.send(object{"method": "item/fileChange/patchUpdated", "params": params})
			case "terminal":
				history.Status = "completed"
			case "new-turn":
				list.send(object{"method": "turn/started", "params": object{"threadId": tid, "turn": turn{ID: "later", Status: "inProgress"}}})
			case "completed-during-replay":
				list.send(object{"method": "item/completed", "params": object{"threadId": tid, "turnId": "current", "item": change("done")}})
			}
			list.reply(page[turn]{Data: []turn{history}})
			v := <-answer
			if scenario == "history" || scenario == "updated" {
				card, ok := v.(approval.Request)
				if !ok || card.Details == nil || card.Details.Operation != "patch" || len(card.Details.Changes) != 1 || card.Details.Changes[0].Diff != want {
					t.Fatalf("wrong replay result %T %+v", v, v)
				}
				query.IncludeChanges = false
				var e error
				v, e = c.Read(t.Context(), query)
				if e != nil {
					t.Fatal(e)
				}
			}
			delta, ok := v.(message.Delta)
			if !ok {
				t.Fatalf("stale approval replaced the stream: %T", v)
			}
			if scenario == "new-turn" {
				if delta.TurnID != "later" || delta.Text != "" || delta.Final {
					t.Fatalf("overwrote live turn: %+v", delta)
				}
			} else if delta.TurnID != "current" || delta.Text != "from history" || delta.Final != (scenario == "terminal") {
				t.Fatalf("history skipped after a replayed request: %+v", delta)
			}
		})
	}
}

func TestReviewDoesNotBlockRPCOrReviveRetiredSlot(t *testing.T) {
	for _, change := range []string{"resolved", "replacement", "turn-ended", "closed"} {
		t.Run(change, func(t *testing.T) {
			f := newSessionFixture(t)
			c := f.client
			s := c.bind(f.project, tid)
			s.syncTurn(turn{ID: "turn", Status: "inProgress"})
			preview := func(value string) object {
				return object{"threadId": tid, "turnId": "turn", "itemId": "edit", "changes": []any{object{"path": "queued.go", "kind": object{"type": "add"}, "diff": value}}}
			}
			sendEvent(c, "item/fileChange/patchUpdated", preview("old"), "")
			data, _ := json.Marshal(object{"threadId": tid, "turnId": "turn", "itemId": "edit"})
			work := c.event(packet{ID: json.RawMessage("81"), Params: data, Method: "item/fileChange/requestApproval"})
			if work == nil {
				t.Fatal("file approval was not staged for background inspection")
			}
			// Hold the first inspection after its snapshot has been taken. The real
			// WebSocket reader must process both invalidation and an unrelated RPC.
			slot := c.nextReview(s)
			if slot == nil || slot.loading.preview.Changes[0].Diff != "old" {
				t.Fatal("no original snapshot")
			}
			rpc := make(chan error, 1)
			go func() { rpc <- c.call(t.Context(), "probe", object{"threadId": foreign}, nil) }()
			req := f.next("probe")
			switch change {
			case "resolved":
				req.send(object{"method": "serverRequest/resolved", "params": object{"threadId": tid, "requestId": 81}})
			case "replacement":
				req.send(object{"method": "item/fileChange/patchUpdated", "params": preview("updated")})
			case "turn-ended":
				req.send(object{"method": "turn/completed", "params": object{"threadId": tid, "turn": turn{ID: "turn", Status: "completed"}}})
			case "closed":
				req.send(object{"method": "thread/closed", "params": object{"threadId": tid}})
			}
			req.reply(object{})
			if e := <-rpc; e != nil {
				t.Fatal("slow review prevented the RPC reply", e)
			}
			c.inspectReview(s, slot)
			work()
			c.mu.Lock()
			defer c.mu.Unlock()
			if change == "closed" {
				if c.states[tid] != nil {
					t.Fatal("closed thread returned")
				}
			} else if change == "replacement" {
				if len(s.pending) != 1 || s.pending[0].msg.Details == nil || s.pending[0].msg.Details.Changes[0].Diff != "updated" {
					t.Fatal("published superseded preview")
				}
			} else if len(s.pending) != 0 {
				t.Fatal("retired approval was resurrected")
			}
		})
	}
}
