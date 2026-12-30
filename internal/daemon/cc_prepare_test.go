package daemon

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/session"
)

type prepareAdapter struct {
	agents.Adapter
	name    string
	runtime agents.Runtime
}

func (a prepareAdapter) Name() string                                 { return a.name }
func (a prepareAdapter) Open(context.Context) (agents.Runtime, error) { return a.runtime, nil }

// Returning the same backing slice catches response projection accidentally
// changing what another phone would see. No Send, Start, or History is provided.
type prepareRuntime struct {
	agents.Runtime
	capabilities []string
	projects     []session.Project
	calls        []session.List
	err          error
}

func (a *prepareRuntime) Capabilities() []string { return a.capabilities }
func (a *prepareRuntime) Close() error           { return nil }
func (a *prepareRuntime) List(_ context.Context, q session.List) (session.Snapshot, error) {
	a.calls = append(a.calls, q)
	return session.Snapshot{Agent: q.Agent, Projects: a.projects, Sessions: []session.Info{}}, a.err
}

func ccPrepareFrame(t *testing.T, id string, q session.List) hostRequest {
	t.Helper()
	caps := []string{"session.list", "message.start-options"}
	if q.IncludeStartRecovery {
		caps = append(caps, "session.prepare-start")
	}
	intent := ""
	if q.PrepareStart {
		intent = "prepare-start"
	} else if q.IncludeStartModels {
		intent = "start-options"
	}
	return negotiatedRequest(t, id, q.Agent, protocol.SessionList{Agent: q.Agent, Project: q.Project, Offset: q.Offset, Intent: intent}, caps...)
}

func TestCCPrepareStartIsAnExplicitClaimedAction(t *testing.T) {
	rt := &prepareRuntime{
		capabilities: []string{"session.list", "session.start", "message.start-options", "session.prepare-start"},
		projects:     []session.Project{{ID: "p", Name: "P", CanPrepare: true}},
	}
	registry := agents.Registry{prepareAdapter{name: "cc", runtime: rt}}
	if !slices.Contains(snapshot(t.Context(), registry).Agents[0].Capabilities, "session.prepare-start") {
		t.Fatal("missing preparation capability")
	}
	db := &stopStore{seen: map[string]bool{}}
	call := func(id string, q session.List) protocol.Payload {
		t.Helper()
		return deviceReply(t.Context(), db, repo.Link{DeviceID: "test-phone"}, ccPrepareFrame(t, id, q), registry)
	}
	q := session.List{Agent: "cc", Project: "p", IncludeStartRecovery: true, IncludeStartModels: true}
	for range 2 {
		if _, ok := call("poll", q).(session.Snapshot); !ok {
			t.Fatal("passive read rejected")
		}
	}
	if !slices.Equal(rt.calls, []session.List{q, q}) || len(db.seen) != 0 {
		t.Fatal("poll claimed a command or requested a wake")
	}
	read := q
	q.PrepareStart = true
	answer, ok := call("wake", q).(session.Snapshot)
	if !ok || len(answer.Projects) != 1 || !answer.Projects[0].CanPrepare || answer.Projects[0].CanCreate || !db.seen["wake"] {
		t.Fatal("prepare was not claimed or granted creation")
	}
	for _, test := range []struct {
		id, project string
		revoked     bool
	}{
		{"wake", "p", false}, {"wake", "other", false}, {"revoked", "p", true},
	} {
		db.revoked = test.revoked
		next := q
		next.Project = test.project
		got, ok := call(test.id, next).(session.Result)
		if !ok || got.Accepted || got.Code != "duplicate_or_revoked" {
			t.Fatalf("unexpected replay result %+v", got)
		}
	}
	if !slices.Equal(rt.calls, []session.List{read, read, q}) || len(db.seen) != 1 {
		t.Fatal("a duplicate or revoked action reached the adapter", rt.calls)
	}
	// A missing response does not establish whether Desktop already navigated.
	db.revoked = false
	rt.err = context.DeadlineExceeded
	if got := call("uncertain", q).(session.Result); got.Code != "not_available" || got.Accepted {
		t.Fatal(got)
	}
	rt.err = nil
	if got := call("uncertain", q).(session.Result); got.Code != "duplicate_or_revoked" || got.Accepted || len(rt.calls) != 4 {
		t.Fatal("uncertain operation was replayed")
	}
}

func TestCCPrepareStartRequiresCapableDesktop(t *testing.T) {
	q := session.List{Agent: "cc", Project: "p", PrepareStart: true, IncludeStartRecovery: true, IncludeStartModels: true}
	for _, scenario := range []string{"unsupported", "no-capabilities", "other-agent", "invalid"} {
		t.Run(scenario, func(t *testing.T) {
			rt := &prepareRuntime{capabilities: []string{"session.list", "session.prepare-start"}}
			a := prepareAdapter{name: "cc", runtime: rt}
			f := ccPrepareFrame(t, "prepare", q)
			switch scenario {
			case "unsupported":
				rt.capabilities = []string{"session.list", "session.start"}
			case "no-capabilities":
				a.runtime = struct{ agents.Runtime }{rt}
			case "other-agent":
				a.name = "agy"
				f.Agent = "agy"
			case "invalid":
				f.Body.(*session.List).Offset = 1
			}
			db := &stopStore{seen: map[string]bool{}}
			got, ok := deviceReply(t.Context(), db, repo.Link{}, f, agents.Registry{a}).(session.Result)
			if !ok || got.Code != "not_available" || got.Accepted || len(db.seen) != 0 || len(rt.calls) != 0 {
				t.Fatalf("ineligible draft reached the adapter or store: %+v", got)
			}
		})
	}
}

func TestCCPrepareStartResponseProjection(t *testing.T) {
	rt := &prepareRuntime{capabilities: []string{"session.list", "message.start-options", "session.prepare-start"}, projects: []session.Project{
		{ID: "cold", Name: "Cold", CanPrepare: true},
		{ID: "ready", Name: "Ready", CanCreate: true, StartModels: []session.Model{{ID: "m", Name: "M", Efforts: []string{"high"}}}},
	}}
	reg := agents.Registry{prepareAdapter{name: "cc", runtime: rt}}
	for _, flags := range []struct{ models, recovery bool }{{false, false}, {true, false}, {false, true}, {true, true}, {false, false}} {
		q := session.List{Agent: "cc", IncludeStartModels: flags.models, IncludeStartRecovery: flags.recovery}
		f := ccPrepareFrame(t, "catalog", q)
		v := deviceReply(t.Context(), nil, repo.Link{}, f, reg)
		wire, err := (protocol.Frame{ID: "response", ReplyTo: f.ID, Body: v}).Encode()
		if err != nil || bytes.Contains(wire, []byte("can_prepare")) != flags.recovery || bytes.Contains(wire, []byte("start_models")) != flags.models {
			t.Fatalf("wrong wire shape %+v %s", flags, wire)
		}
		reply, err := protocol.Decode(wire)
		if err != nil {
			t.Fatal(err)
		}
		p := reply.Body.(*session.Snapshot).Projects
		if len(p) != 2 || p[0].CanPrepare != flags.recovery || p[0].CanCreate || !p[1].CanCreate || p[1].CanPrepare || (len(p[1].StartModels) == 1) != flags.models {
			t.Fatal("projection changed semantics", p)
		}
		if !rt.projects[0].CanPrepare || len(rt.projects[1].StartModels) != 1 {
			t.Fatal("projection corrupted shared runtime data")
		}
	}
}

type sleepingDesktop struct {
	*prepareRuntime
	calls int
}

func (s *sleepingDesktop) History(context.Context, session.History) (session.Page, error) {
	s.calls++
	return session.Page{}, s.err
}

func TestHistoryWakeReturnsStatusOnlyOnClaimedAction(t *testing.T) {
	rt := &sleepingDesktop{prepareRuntime: &prepareRuntime{capabilities: []string{"session.history"}}}
	db := &stopStore{seen: map[string]bool{}}
	call := func(name, id string, wake bool) session.Result {
		reg := agents.Registry{prepareAdapter{name: name, runtime: rt}}
		f := negotiatedRequest(t, id, name, protocol.SessionHistory{SessionID: "sleeping", Wake: wake}, "session.history")
		return deviceReply(t.Context(), db, repo.Link{DeviceID: "test-phone"}, f, reg).(session.Result)
	}
	rt.err = agents.ErrDesktopOffline
	if got := call("cc", "passive", false); got.Code != "not_available" || len(db.seen) != 0 {
		t.Fatal(got)
	}
	if got := call("cc", "initial", true); got.Accepted || got.Code != "desktop_offline" {
		t.Fatal(got)
	}
	rt.err = agents.ErrDesktopWaking
	if got := call("cc", "initial", true); got.Code != "duplicate_or_revoked" {
		t.Fatal(got)
	}
	if got := call("cc", "retry", true); got.Accepted || got.Code != "desktop_waking" {
		t.Fatal(got)
	}
	if got := call("codex", "other", true); got.Code != "not_available" || rt.calls != 3 {
		t.Fatal(got, rt.calls)
	}
}

func TestOfflineDraftNoticeRequiresClaimedPrepare(t *testing.T) {
	rt := &prepareRuntime{capabilities: []string{"session.list", "session.start", "message.start-options", "session.prepare-start"}, err: agents.ErrDesktopOffline}
	db := &stopStore{seen: map[string]bool{}}
	registry := agents.Registry{prepareAdapter{name: "cc", runtime: rt}}
	for _, prepare := range []bool{false, true} {
		q := session.List{Agent: "cc", Project: "p", IncludeStartRecovery: true, IncludeStartModels: true, PrepareStart: prepare}
		f := ccPrepareFrame(t, "visit", q)
		got := deviceReply(t.Context(), db, repo.Link{DeviceID: "phone"}, f, registry).(session.Result)
		if got.Accepted || (got.Code == "desktop_offline") != prepare || db.seen["visit"] != prepare {
			t.Fatal(got)
		}
	}
}
