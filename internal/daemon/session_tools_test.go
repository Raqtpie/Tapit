package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/session"
)

type toolsRuntime struct {
	prepareRuntime
	received   []protocol.Payload
	panel      session.Panel
	commands   session.Commands
	result     session.CommandResult
	prediction session.Prediction
	workspace  session.Workspace
	created    session.Info
}

func (r *toolsRuntime) Panel(_ context.Context, q session.PanelRead) (session.Panel, error) {
	r.received = append(r.received, q)
	return r.panel, r.err
}

func (r *toolsRuntime) Commands(_ context.Context, q session.CommandsRead) (session.Commands, error) {
	r.received = append(r.received, q)
	return r.commands, r.err
}

func (r *toolsRuntime) RunCommand(_ context.Context, q session.RunCommand) (session.CommandResult, error) {
	r.received = append(r.received, q)
	return r.result, r.err
}

func (r *toolsRuntime) Predict(_ context.Context, q session.Predict) (session.Prediction, error) {
	r.received = append(r.received, q)
	return r.prediction, r.err
}

func (r *toolsRuntime) Workspace(_ context.Context, q session.WorkspaceRead) (session.Workspace, error) {
	r.received = append(r.received, q)
	return r.workspace, r.err
}

func (r *toolsRuntime) Start(_ context.Context, q session.Start) (session.Info, error) {
	r.received = append(r.received, q)
	return r.created, r.err
}

func newToolsRuntime() *toolsRuntime {
	return &toolsRuntime{
		prepareRuntime: prepareRuntime{capabilities: []string{
			"session.panel", "session.commands", "session.predict", "session.worktree", "session.start", "session.history", "message.send",
		}},
		panel: session.Panel{SessionID: "s", Project: "p", Items: []session.PanelItem{{
			Kind: "side", ID: "item", Title: "Related", SessionID: "related", Project: "p", CanOpen: true, CanSend: true,
		}}},
		commands: session.Commands{SessionID: "s", Project: "p", Items: []session.Command{{
			ID: "native", Name: "compact", Source: "builtin", Args: true,
		}}},
		result:     session.CommandResult{SessionID: "s", Project: "p", ID: "native", Started: true},
		prediction: session.Prediction{SessionID: "s", Project: "p", TurnID: "t", Text: "Run tests"},
		workspace:  session.Workspace{Agent: "codex", Project: "p", Current: "main", Branches: []session.Branch{{Name: "main", Revision: strings.Repeat("a", 40)}}},
		created:    session.Info{ID: "new", Project: "p"},
	}
}

type toolCase struct {
	request, reply protocol.Payload
	claimed        bool
	failure        string
}

func toolsCases(r *toolsRuntime) []toolCase {
	return []toolCase{
		{session.PanelRead{SessionID: "s", Project: "p"}, &r.panel, false, "not_available"},
		{session.CommandsRead{SessionID: "s", Project: "p"}, &r.commands, false, "not_available"},
		{session.WorkspaceRead{Agent: "codex", Project: "p"}, &r.workspace, false, "not_available"},
		{session.RunCommand{SessionID: "s", Project: "p", ID: "native", Args: "focus", Confirmed: true}, &r.result, true, "rejected_or_unknown"},
		{session.Predict{SessionID: "s", Project: "p", TurnID: "t"}, &r.prediction, true, "not_available"},
		{session.Start{Agent: "codex", Project: "p", Text: "first", Worktree: &session.Worktree{Base: "main", Revision: strings.Repeat("a", 40)}},
			&session.Snapshot{Agent: "codex", Sessions: []session.Info{r.created}}, true, "creation_not_confirmed"},
	}
}

func TestSessionToolsNegotiatedPerAgentAndClaimedOnce(t *testing.T) {
	live := newToolsRuntime()
	// An older adapter cannot enable controls by advertising labels alone.
	legacy := &prepareRuntime{capabilities: live.capabilities}
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: live}, prepareAdapter{name: "cc", runtime: legacy}}
	db := replyStore{&stopStore{seen: map[string]bool{}}}
	c, _ := pipeControl(t, t.Context(), "phone", db, reg)
	hello := func(offer protocol.Offer) *protocol.DeviceSnapshot {
		return controlRPC(t, c, "hello", "", protocol.DeviceHello{DeviceID: "phone", Offer: offer}).(*protocol.DeviceSnapshot)
	}
	call := func(agent string, q protocol.Payload) protocol.Payload {
		t.Helper()
		switch v := q.(type) {
		case session.WorkspaceRead:
			v.Agent = agent
			q = v
		case session.Start:
			v.Agent = agent
			q, agent = v, ""
		}
		return controlRPC(t, c, q.Kind(), agent, q)
	}
	cases := toolsCases(live)
	hello(protocol.HostOffer(live.capabilities)) // Missing agent.route, even for a worktree start.
	for _, tc := range cases {
		q := tc.request
		if got := call("codex", q).(*session.Result); got.Accepted || got.Code != "not_available" {
			t.Fatal("unnegotiated action", q.Kind(), got)
		}
	}
	state := hello(protocol.ClientOffer())
	for _, cap := range []string{"session.panel", "session.commands", "session.predict", "session.worktree"} {
		if !state.Agents[0].Offer.Has("controls", cap) || state.Agents[1].Offer.Has("controls", cap) {
			t.Fatal("wrong agent offer", cap)
		}
	}
	for _, tc := range cases {
		if got := call("cc", tc.request).(*session.Result); got.Accepted || got.Code != "not_available" {
			t.Fatal("cross-agent operation", tc.request.Kind(), got)
		}
	}
	if len(db.seen) != 0 || len(live.received) != 0 {
		t.Fatal("unnegotiated operations reached the store or adapter")
	}
	var requests []protocol.Payload
	for _, tc := range cases {
		q := tc.request
		requests = append(requests, q)
		if got := call("codex", q); !reflect.DeepEqual(got, tc.reply) {
			t.Fatalf("wrong reply for %s: %#v", q.Kind(), got)
		}
		if db.seen[q.Kind()] != tc.claimed {
			t.Fatal("unexpected claim status", q.Kind())
		}
		if tc.claimed {
			if got := call("codex", q).(*session.Result); got.Accepted || got.Code != "duplicate_or_revoked" {
				t.Fatal("replay", q.Kind(), got)
			}
		}
	}
	if !reflect.DeepEqual(live.received, requests) || len(db.seen) != 3 {
		t.Fatal("changed or repeated a host request", live.received)
	}
}

func TestSessionToolsRecheckLiveCapabilitiesBeforeDispatch(t *testing.T) {
	r := newToolsRuntime()
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: r}}
	caps := r.capabilities
	db := &stopStore{seen: map[string]bool{}}
	deny := func(q hostRequest, code string) {
		t.Helper()
		if got := deviceReply(t.Context(), db, repo.Link{}, q, reg); got != (session.Result{Code: code}) || len(db.seen) != 0 || len(r.received) != 0 {
			t.Fatal("failed preflight reached the host or claimed a request", q.Body, got)
		}
	}
	for _, tc := range toolsCases(r) {
		q := negotiatedRequest(t, "request", "codex", tc.request, caps...)
		r.capabilities = nil
		code := "not_available"
		if _, ok := q.Body.(*session.Start); ok {
			code = "start_not_dispatched"
		}
		deny(q, code)
		r.capabilities = caps
		switch v := q.Body.(type) {
		case *session.Start, *session.WorkspaceRead:
			for _, only := range []string{"session.worktree", "session.start"} {
				r.capabilities = []string{only}
				if slices.Contains(snapshot(t.Context(), reg).Agents[0].Capabilities, "session.worktree") {
					t.Fatal("worktree without both features")
				}
				deny(q, code)
			}
			r.capabilities = caps
			reg[0] = prepareAdapter{name: "codex", runtime: &prepareRuntime{capabilities: caps}}
			deny(q, code)
			reg[0] = prepareAdapter{name: "codex", runtime: r}
		case *session.RunCommand:
			v.Confirmed = false
			deny(q, "not_available")
			v.Confirmed = true
		}
		switch v := q.Body.(type) {
		case *session.WorkspaceRead:
			v.Agent = "cc"
			deny(q, "not_available")
		case *session.Start, *session.RunCommand, *session.Predict:
			db.revoked = true
			deny(q, "duplicate_or_revoked")
			db.revoked = false
		}
	}
}

func TestSessionToolsRejectStaleAndMalformedReplies(t *testing.T) {
	for _, tc := range toolsCases(newToolsRuntime()) {
		t.Run(tc.request.Kind(), func(t *testing.T) {
			for _, scenario := range []string{"mismatch", "invalid", "timeout"} {
				r := newToolsRuntime()
				switch scenario {
				case "mismatch":
					r.panel.Project, r.commands.SessionID, r.workspace.Agent = "other", "other", "cc"
					r.result.ID, r.prediction.TurnID, r.created.Project = "other", "other", "other"
				case "invalid":
					r.panel.Items[0].Title, r.commands.Items[0].ID, r.workspace.Branches[0].Revision = "", "", "stale"
					r.result.Started, r.prediction.Text, r.created.ID = false, "/compact", ""
				case "timeout":
					r.err = context.DeadlineExceeded
				}
				reg := agents.Registry{prepareAdapter{name: "codex", runtime: r}}
				db := &stopStore{seen: map[string]bool{}}
				q := negotiatedRequest(t, "once", "codex", tc.request, r.capabilities...)
				send := func() protocol.Payload { return deviceReply(t.Context(), db, repo.Link{}, q, reg) }
				if got := send(); got != (session.Result{Code: tc.failure}) {
					t.Fatalf("unexpected %s reply: %#v", scenario, got)
				}
				if tc.claimed && (send() != (session.Result{Code: "duplicate_or_revoked"}) || len(r.received) != 1) {
					t.Fatal("uncertain operation was repeated", scenario)
				}
			}
		})
	}
}

func TestPanelNarrowsLiveActionsWithoutChangingHostState(t *testing.T) {
	r := newToolsRuntime()
	reg := agents.Registry{prepareAdapter{name: "codex", runtime: r}}
	q := negotiatedRequest(t, "panel", "codex", session.PanelRead{SessionID: "s", Project: "p"}, r.capabilities...)
	original := r.panel.Items[0]
	for _, caps := range [][]string{{"session.panel", "message.send"}, {"session.panel", "session.history"}, r.capabilities} {
		r.capabilities = caps
		item := deviceReply(t.Context(), nil, repo.Link{}, q, reg).(session.Panel).Items[0]
		open := slices.Contains(caps, "session.history")
		if item.CanOpen != open || item.CanSend != (open && slices.Contains(caps, "message.send")) ||
			(item.SessionID != "") != open || (item.Project != "") != open || r.panel.Items[0] != original {
			t.Fatal("incorrect live panel actions", caps, item)
		}
	}
}

type slowPredictor struct {
	prepareRuntime
	calls   atomic.Int32
	entered chan struct{}
}

func (r *slowPredictor) Predict(ctx context.Context, q session.Predict) (session.Prediction, error) {
	if r.calls.Add(1) == 1 {
		close(r.entered)
		<-ctx.Done()
		return session.Prediction{}, ctx.Err()
	}
	return session.Prediction{SessionID: q.SessionID, Project: q.Project, TurnID: q.TurnID, Text: "Suggestion"}, nil
}

func TestSimultaneousPredictionsAcrossPhones(t *testing.T) {
	r := &slowPredictor{prepareRuntime: prepareRuntime{capabilities: []string{"session.predict"}}, entered: make(chan struct{})}
	router := &deviceRouter{adapters: agents.Registry{prepareAdapter{name: "cc", runtime: r}, prepareAdapter{name: "codex", runtime: r}}}
	send := func(ctx context.Context, phone, agent, id, turn string, db *stopStore) protocol.Payload {
		q := hostRequest{ID: id, Agent: agent, Body: &session.Predict{SessionID: "s", Project: "p", TurnID: turn}}
		return router.deviceReply(ctx, db, repo.Link{DeviceID: phone}, q)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan protocol.Payload, 1)
	go func() { done <- send(ctx, "a", "cc", "one", "t", &stopStore{seen: map[string]bool{}}) }()
	select {
	case <-r.entered:
	case <-time.After(time.Second):
		t.Fatal("prediction did not reach the adapter")
	}
	db := &stopStore{seen: map[string]bool{}}
	b := func(agent, id, turn string) protocol.Payload { return send(t.Context(), "b", agent, id, turn, db) }
	dup := session.Result{Code: "duplicate_or_revoked"}
	if got := b("cc", "two", "t"); got != dup || r.calls.Load() != 1 {
		t.Fatal("concurrent generation or shared result", got)
	}
	if b("codex", "three", "t").Kind() != "session.prediction" || b("cc", "four", "next").Kind() != "session.prediction" {
		t.Fatal("distinct agent or turn was blocked")
	}
	cancel()
	if <-done != (session.Result{Code: "not_available"}) || b("cc", "two", "t") != dup ||
		b("cc", "five", "t").Kind() != "session.prediction" || r.calls.Load() != 4 {
		t.Fatal("claim replayed or in-flight slot not released on cancellation")
	}
}

func TestToolCatalogBudget(t *testing.T) {
	var rows []session.PanelItem
	for i := 0; i < 256; i++ {
		rows = append(rows, session.PanelItem{Kind: "source", ID: fmt.Sprint(i), Title: "Task", Detail: strings.Repeat("<", 1024)})
	}
	var incomplete bool
	prefix := fitCatalog(rows, &incomplete)
	if len(prefix) < 1 || !incomplete || len(prefix) >= len(rows) {
		t.Fatal("oversized or missing prefix")
	}
	reply := session.Panel{Project: "project", SessionID: "session", Items: prefix, Incomplete: incomplete}
	data, err := json.Marshal(reply)
	if !reply.Valid() || err != nil || len(data) > protocol.MaxBytes-1024 {
		t.Fatal("panel size", len(data))
	}
}
