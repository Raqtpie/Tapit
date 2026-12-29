package codex

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

const (
	relAgent  = "21a2a8cf-82c3-7ce1-949e-d5e88f83f24f"
	relNested = "31a2a8cf-82c3-7ce1-949e-d5e88f83f24f"
	relFork   = "41a2a8cf-82c3-7ce1-949e-d5e88f83f24f"
	relBad    = "51a2a8cf-82c3-7ce1-949e-d5e88f83f24f"
)

func relationRow(f *sessionFixture, kind, id, owner string) thread {
	t := f.row(id)
	t.Source = json.RawMessage(`"vscode"`)
	t.Name = kind
	switch kind {
	case "side":
		t.AttachedToThreadID = owner
		t.ForkedFromID = owner
	case "agent":
		t.ParentThreadID = owner
		t.Source = json.RawMessage(`{"subAgent":{"thread_spawn":{"parent_thread_id":"` + owner + `"}}}`)
	case "fork":
		t.ForkedFromID = owner
	}
	return t
}

func relationRequest(f *sessionFixture, method string) (fixtureCall, object) {
	f.t.Helper()
	q := f.next(method)
	var p object
	if json.Unmarshal(q.Params, &p) != nil {
		f.t.Fatal("invalid request")
	}
	if method == "thread/list" && (p["currentAccountOnly"] != true || p["archived"] != false || p["useStateDbOnly"] != true) {
		f.t.Fatalf("unsafe list %v", p)
	}
	return q, p
}
func relationCheck(f *sessionFixture, row thread, kind, owner string) {
	f.t.Helper()
	q, p := relationRequest(f, "thread/list")
	ids, ok := p["includedThreadIds"].([]any)
	if !ok || len(ids) != 1 || ids[0] != row.ID || (kind != "" && p[kind] != owner) {
		f.t.Fatalf("wrong binding check %v", p)
	}
	q.reply(object{"data": []thread{row}})
}
func targetCall(f *sessionFixture, method, id string) fixtureCall {
	f.t.Helper()
	q, p := relationRequest(f, method)
	if p["threadId"] != id || method == "thread/read" && p["includeTurns"] != false {
		f.t.Fatalf("wrong chat or data requested by %s: %v", method, p)
	}
	return q
}
func bindSideFixture(f *sessionFixture) thread {
	side := relationRow(f, "side", foreign, tid)
	p := f.project
	p.relation = &threadRelation{kind: "side", id: foreign, owner: tid, projectID: side.ProjectID}
	f.client.rememberRelation(p)
	return side
}

func TestPanelRelationsSeparateSideDescendantAndOrdinaryFork(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	root := relationRow(f, "root", tid, "")
	side := relationRow(f, "side", foreign, tid)
	first := relationRow(f, "agent", relAgent, tid)
	first.AgentNickname = "Explorer"
	first.AgentRole = "review"
	second := relationRow(f, "agent", relNested, relAgent)
	bad := relationRow(f, "side", relBad, tid)
	bad.ProjectID = "other"
	fork := relationRow(f, "fork", relFork, tid)
	ok := true
	fork.CanAcceptDirectInput = &ok
	first.CanAcceptDirectInput = &ok // an agent can never be an ordinary chat
	type result struct {
		rows    []session.PanelItem
		partial bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		items, incomplete, err := f.client.panelRelations(t.Context(), f.project, root)
		done <- result{items, incomplete, err}
	}()
	q, p := relationRequest(f, "thread/list")
	if p["attachedToThreadId"] != tid || p["ancestorThreadId"] != nil || p["parentThreadId"] != nil {
		t.Fatal(p)
	}
	q.reply(object{"data": []thread{bad, side, side}})
	live := side
	live.CanAcceptDirectInput = &ok
	targetCall(f, "thread/read", foreign).reply(object{"thread": live})
	q, p = relationRequest(f, "thread/list")
	if p["ancestorThreadId"] != tid || p["parentThreadId"] != nil || p["attachedToThreadId"] != nil {
		t.Fatal(p)
	}
	q.reply(object{"data": []thread{second}, "nextCursor": "more"})
	q, p = relationRequest(f, "thread/list")
	if p["cursor"] != "more" || p["ancestorThreadId"] != tid {
		t.Fatal(p)
	}
	q.reply(object{"data": []thread{first}})
	q, p = relationRequest(f, "thread/list")
	if p["attachedToThreadId"] != nil || p["ancestorThreadId"] != nil {
		t.Fatal(p)
	}
	q.reply(object{"data": []thread{root, side, first, second, fork}})
	out := <-done
	if out.err != nil || out.partial || len(out.rows) != 4 {
		t.Fatalf("%+v", out)
	}
	want := []string{"side", "agent", "agent", "fork"}
	for i, it := range out.rows {
		if it.Kind != want[i] || !it.CanOpen || !it.Valid() || it.CanSend != (it.Kind != "agent") {
			t.Fatalf("bad target %+v", it)
		}
	}
	if out.rows[0].SessionID != prefix+foreign || out.rows[1].Title != "Explorer" || out.rows[1].Detail != "review" {
		t.Fatalf("%+v", out.rows)
	}
	if f.client.knownRelation(relBad).relation != nil || f.client.knownRelation(relFork).relation != nil {
		t.Fatal("cross-project or ordinary target took a related binding")
	}
	if f.project.matches(side) || f.project.matches(first) {
		t.Fatal("related targets leaked into ordinary scope")
	}
}

func TestSideChatRequiresFreshHostGrantAndExactDestination(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	side := bindSideFixture(f)
	c := f.client
	allow := true
	side.CanAcceptDirectInput = &allow
	send := func() chan error {
		done := make(chan error, 1)
		go func() { done <- c.Send(t.Context(), message.Send{SessionID: prefix + foreign, Text: "test"}) }()
		relationCheck(f, f.row(tid), "", "")
		relationCheck(f, side, "attachedToThreadId", tid)
		return done
	}
	done := send()
	targetCall(f, "thread/resume", foreign).reply(object{"thread": side})
	targetCall(f, "thread/turns/list", foreign).reply(object{"data": []turn{}})
	targetCall(f, "thread/read", foreign).reply(object{"thread": side})
	targetCall(f, "turn/start", foreign).reply(object{"turn": object{"id": "new", "status": "completed"}})
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	denied := false
	for _, flag := range []*bool{nil, &denied} {
		done = send()
		live := side
		live.CanAcceptDirectInput = flag
		targetCall(f, "thread/read", foreign).reply(object{"thread": live})
		select {
		case e := <-done:
			if !errors.Is(e, agents.ErrPromptNotSubmitted) {
				t.Fatalf("unexpected error %v", e)
			}
		case q := <-f.calls:
			t.Fatalf("sent after lost grant: %s", q.Method)
		case <-time.After(2 * time.Second):
			t.Fatal("send stalled")
		}
	}
	side.AttachedToThreadID = relBad
	if e := <-send(); e == nil {
		t.Fatal("reparented side chat remained writable")
	}
}

func TestAgentHistoryIsStaticAndRequiresCompleteLiveChain(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	first := relationRow(f, "agent", relAgent, tid)
	second := relationRow(f, "agent", relNested, relAgent)
	p := f.project
	p.relation = &threadRelation{kind: "agent", id: relAgent, owner: tid, projectID: p.Native}
	p.relation = &threadRelation{kind: "agent", id: relNested, owner: relAgent, projectID: p.Native, parent: p.relation}
	c := f.client
	c.rememberRelation(p)
	if e := c.Send(t.Context(), message.Send{SessionID: prefix + relNested, Text: "blocked"}); e == nil {
		t.Fatal("read-only agent accepted input")
	}
	type result struct {
		page session.Page
		err  error
	}
	read := func() chan result {
		done := make(chan result, 1)
		go func() {
			v, err := c.History(t.Context(), session.History{SessionID: prefix + relNested, Reader: "phone", IncludeProcess: true})
			done <- result{v, err}
		}()
		relationCheck(f, f.row(tid), "", "")
		relationCheck(f, first, "parentThreadId", tid)
		relationCheck(f, second, "parentThreadId", relAgent)
		return done
	}
	done := read()
	targetCall(f, "thread/turns/list", relNested).reply(object{"data": []turn{{ID: "a", Status: "completed", Items: []item{{ID: "t", Type: "agentMessage", Text: "agent result"}}}}})
	out := <-done
	if out.err != nil || len(out.page.Entries) != 1 || out.page.Entries[0].Text != "agent result" {
		t.Fatalf("preview %+v", out)
	}
	c.mu.Lock()
	count := len(c.states)
	c.mu.Unlock()
	if count != 0 {
		t.Fatal("agent preview subscribed to live events")
	}
	second.Cwd += "/elsewhere"
	if out = <-read(); out.err == nil || len(out.page.Entries) != 0 {
		t.Fatal("stale preview escaped")
	}
}

func TestRelationsRejectUnknownSourcesAndAmbiguousEnvironments(t *testing.T) {
	f := newSessionFixture(t)
	p := f.project
	p.relation = &threadRelation{kind: "agent", id: relAgent, owner: tid, projectID: p.Native}
	ok := relationRow(f, "agent", relAgent, tid)
	if !p.matches(ok) {
		t.Fatal("valid agent rejected")
	}
	for _, change := range []func(*thread){
		func(t *thread) { t.ID = foreign },
		func(t *thread) { t.ProjectID = "other" },
		func(t *thread) { t.Archived = true },
		func(t *thread) { t.Ephemeral = true },
		func(t *thread) { t.Source = json.RawMessage(`{"subAgent":"compact"}`) },
		func(t *thread) { t.ParentThreadID = foreign },
		func(t *thread) { t.AttachedToThreadID = foreign },
		func(t *thread) { t.Environments = []threadEnvironment{{EnvironmentID: "remote", Cwd: t.Cwd}} },
	} {
		row := ok
		change(&row)
		if p.matches(row) {
			t.Fatal("bad agent admitted")
		}
	}
}

// An unloaded chat can be opened but has no implicit input grant. Opening
// alone must not confer a grant; a fresh read of that side chat must do so.
func TestSideChatRefreshAfterExplicitNavigation(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	root := relationRow(f, "root", tid, "")
	side := relationRow(f, "side", foreign, tid)
	side.Status.Type = "notLoaded"
	c := f.client
	for i := 0; i < 3; i++ {
		type result struct {
			rows    []session.PanelItem
			partial bool
			err     error
		}
		done := make(chan result, 1)
		go func() {
			items, partial, e := c.panelRelations(t.Context(), f.project, root)
			done <- result{items, partial, e}
		}()
		q, _ := relationRequest(f, "thread/list")
		q.reply(object{"data": []thread{side}})
		if i > 0 {
			live := side
			live.Status.Type = "idle"
			yes := i == 1
			live.CanAcceptDirectInput = &yes
			targetCall(f, "thread/read", foreign).reply(object{"thread": live})
		}
		q, _ = relationRequest(f, "thread/list")
		q.reply(object{"data": []thread{}})
		q, _ = relationRequest(f, "thread/list")
		q.reply(object{"data": []thread{root}})
		out := <-done
		if out.err != nil || out.partial || len(out.rows) != 1 || !out.rows[0].CanOpen || out.rows[0].CanSend != (i == 1) {
			t.Fatalf("step %d: %+v", i, out)
		}
		if i == 0 {
			c.bind(c.knownRelation(side.ID), side.ID)
		}
	}
}

func TestSideChatSteerOnlyToLiveTurn(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	side := bindSideFixture(f)
	c := f.client
	s := c.bind(c.knownRelation(side.ID), side.ID)
	s.turnID, s.status = "t-2", "running"
	yes := true
	side.Status.Type = "active"
	side.CanAcceptDirectInput = &yes
	input := message.Steer{SessionID: prefix + side.ID, TurnID: s.turnID, Text: "check this"}
	done := make(chan error, 1)
	go func() { done <- c.Steer(t.Context(), input) }()
	relationCheck(f, f.row(tid), "", "")
	relationCheck(f, side, "attachedToThreadId", tid)
	targetCall(f, "thread/read", foreign).reply(object{"thread": side})
	q, p := relationRequest(f, "turn/steer")
	if p["threadId"] != side.ID || p["expectedTurnId"] != s.turnID {
		t.Fatal("steer crossed chat or turn boundary")
	}
	q.reply(object{"turnId": s.turnID})
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	side.Status.Type = "idle"
	go func() { done <- c.Steer(t.Context(), input) }()
	relationCheck(f, f.row(tid), "", "")
	relationCheck(f, side, "attachedToThreadId", tid)
	targetCall(f, "thread/read", foreign).reply(object{"thread": side})
	if e := <-done; !errors.Is(e, agents.ErrPromptNotSubmitted) {
		t.Fatal("steer fell through once the turn ended")
	}
}

func TestRelationPaginationRejectsRepeatedCursor(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	done := make(chan bool, 1)
	go func() { _, incomplete := f.client.relationRows(t.Context(), "side", tid); done <- incomplete }()
	for i := 0; i < 2; i++ {
		q, p := relationRequest(f, "thread/list")
		if p["attachedToThreadId"] != tid || i > 0 && p["cursor"] != "repeat" {
			t.Fatal(p)
		}
		q.reply(object{"data": []thread{}, "nextCursor": "repeat"})
	}
	if !<-done {
		t.Fatal("unknown total was treated as complete")
	}
}

func TestSideChatDropsChangedLiveTarget(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	root := relationRow(f, "root", tid, "")
	side := relationRow(f, "side", foreign, tid)
	c := f.client
	done := make(chan bool, 1)
	go func() {
		items, incomplete, e := c.panelRelations(t.Context(), f.project, root)
		done <- e == nil && incomplete && len(items) == 0
	}()
	q, _ := relationRequest(f, "thread/list")
	q.reply(object{"data": []thread{side}})
	side.ProjectID = "another"
	targetCall(f, "thread/read", foreign).reply(object{"thread": side})
	for i := 0; i < 2; i++ {
		q, _ = relationRequest(f, "thread/list")
		q.reply(object{"data": []thread{}})
	}
	if !<-done || c.knownRelation(foreign).relation != nil {
		t.Fatal("stale destination survived a changed host binding")
	}
}

func TestSideChatOwnerDoesNotFollowReassignment(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	side := bindSideFixture(f)
	c := f.client
	p := f.project
	p.relation = &threadRelation{kind: "side", id: side.ID, owner: relFork, projectID: side.ProjectID}
	if c.rememberRelation(p).relation != nil || c.knownRelation(side.ID).relation.owner != tid {
		t.Fatal("existing chat silently moved to a different owner")
	}
	done := make(chan error, 1)
	go func() { done <- c.Send(t.Context(), message.Send{SessionID: prefix + foreign, Text: "denied"}) }()
	q, _ := relationRequest(f, "thread/list")
	q.reply(object{"data": []thread{}})
	if e := <-done; e == nil {
		t.Fatal("lost root authority")
	}
}

func TestForkLineageMayBeMissingFromTheIndex(t *testing.T) {
	f := newSessionFixtureWithCatalog(t, true)
	root := relationRow(f, "root", tid, "")
	root.CreatedAt = 100
	original := relationRow(f, "fork", relFork, tid)
	original.CreatedAt = 101
	yes := true
	original.CanAcceptDirectInput = &yes
	indexed := original
	indexed.ForkedFromID = ""
	indexed.CanAcceptDirectInput = nil
	old := relationRow(f, "other", relBad, "")
	old.CreatedAt = 90
	c := f.client
	done := make(chan bool, 1)
	go func() {
		items, incomplete, e := c.panelRelations(t.Context(), f.project, root)
		done <- e == nil && !incomplete && len(items) == 1 && items[0].Kind == "fork" && items[0].SessionID == prefix+relFork && items[0].CanSend
	}()
	for i := 0; i < 2; i++ {
		q, _ := relationRequest(f, "thread/list")
		q.reply(object{"data": []thread{}})
	}
	q, _ := relationRequest(f, "thread/list")
	q.reply(object{"data": []thread{root, indexed, old}})
	targetCall(f, "thread/read", relFork).reply(object{"thread": original})
	if !<-done {
		t.Fatal("missing independently authorized fork")
	}
}
