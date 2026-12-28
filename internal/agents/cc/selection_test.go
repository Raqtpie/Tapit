//go:build !windows

package cc

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

const pinned = "claude-sonnet-4-6"

func TestDesktopGatewayCatalog(t *testing.T) {
	_, b, ev := isolated(t)
	const route = "bedrock/us.anthropic.claude-opus-5"
	for i := 0; i < 179; i++ {
		ev.Models = append(ev.Models, session.Model{ID: fmt.Sprintf("vendor/item-%d", i)})
	}
	ev.Models = append(ev.Models, session.Model{ID: route, Name: "private deployment label"})
	ev.ModelState = &modelReport{Model: route}
	b.handle("/poll", ev)
	got, err := b.ModelSettings(t.Context(), model.Read{SessionID: ev.ID})
	if err != nil || !got.Valid() || len(got.Models) != 180 || got.Model != route {
		t.Fatalf("received %d models, selection %q, error %v", len(got.Models), got.Model, err)
	}
	last := got.Models[len(got.Models)-1]
	if last.ID != route || last.Name != route || len(last.Efforts) != 0 || firstFamily(route) != "" {
		t.Fatalf("route changed or inferred extra capabilities: %+v", last)
	}
	if !safeModelID("bedrock/eu.anthropic.claude-sonnet-4-6[1m]") {
		t.Fatal("extended context variant missing")
	}
	if !customModelID("gateway/group/sonnet") || firstFamily("gateway/group/sonnet") != "" {
		t.Fatal("named gateway pool is a custom route")
	}
	for _, invalid := range []string{
		"bedrock/example.com/claude-opus-5", "bedrock/us.anthropic.claude-opus-5/test",
		"bedrock/us.anthropic.claude-opus-5.example", "bedrock/user.anthropic.claude-opus-5",
		"bedrock/us.anthropic.claude-opus-5?key=id", "bedrock/us.anthropic.claude-opus-5[1m][1m]",
		"host.invalid/claude-opus-5", "a/b/sonnet",
		"gateway/private/sonnet", "gateway/team/file", "gateway/../opus", "gateway/secret-key/haiku",
	} {
		if safeModelID(invalid) {
			t.Errorf("accepted invalid route %q", invalid)
		}
	}
}

func modelSeed() []session.Model {
	return []session.Model{
		{ID: pinned, Efforts: []string{"low", "medium", "high", "max"}},
		{ID: "haiku", Efforts: []string{"low", "medium"}},
	}
}

func TestPerEngineModels(t *testing.T) {
	_, b, v := isolated(t)
	ctx := t.Context()
	read := model.Read{SessionID: v.ID}
	s, err := b.ModelSettings(ctx, read)
	if err != nil || s.Model != "" || len(s.Models) > 0 || s.Writable {
		t.Fatal("old Mod invented a selection", err)
	}
	v.Models = modelSeed()
	b.handle("/poll", v)
	s, err = b.ModelSettings(ctx, read)
	if err != nil || len(s.Models) != 2 || s.Writable || s.Model != "" {
		t.Fatal("catalog without current model")
	}
	v.ModelState = &modelReport{Model: pinned, Effort: "high", Writable: true}
	b.handle("/poll", v)
	s, err = b.ModelSettings(ctx, read)
	if err != nil || !s.Valid() || s.Model != pinned || !s.Writable || len(s.Models) != 2 || !slices.Contains(b.Capabilities(), "model.set") {
		t.Fatal(s, err)
	}
	s.Models[0].Efforts[0] = "mutated"
	if !b.engines[v.ID].allows(pinned, "low") {
		t.Fatal("snapshot changed live catalog")
	}
	other := session.Info{ID: otherID, Project: v.Project}
	w := event{ID: otherID, Project: v.Project, SID: "different", Self: &other, Models: []session.Model{{ID: "haiku", Efforts: []string{"medium"}}}}
	b.handle("/poll", w)
	page, err := b.List(ctx, session.List{Agent: "cc"})
	if err != nil || len(page.Models) != 1 || !slices.Equal(page.Models[0].Efforts, []string{"medium"}) {
		t.Fatal("unsafe shared catalog", page.Models)
	}
	if current, _ := b.ModelSettings(ctx, read); len(current.Models) != 2 || !slices.Contains(current.Models[0].Efforts, "low") {
		t.Fatal("lost session-specific choices")
	}
	if err := b.Send(ctx, message.Send{SessionID: w.ID, Text: "x", Model: "haiku", Effort: "low"}); err == nil {
		t.Fatal("accepted effort from sibling")
	}
	change := model.Set{SessionID: v.ID, Model: "haiku", Effort: "low", Revision: s.Revision}
	if _, err := b.SetModelSettings(ctx, change); err == nil {
		t.Fatal("accepted a two-field write")
	}
	change.Effort = ""
	v.Models[1].Efforts = []string{"low"}
	b.handle("/poll", v)
	if _, err := b.SetModelSettings(ctx, change); err == nil {
		t.Fatal("reused ticket after catalog changed")
	}
	v.Models = []session.Model{{ID: "https://private.invalid", Efforts: []string{"max"}}}
	b.handle("/poll", v)
	if s, _ := b.ModelSettings(ctx, read); s.Writable || len(s.Models) != 0 {
		t.Fatal("accepted private provider names")
	}
	b.engines[v.ID].seen = time.Now().Add(-modeTTL - time.Second)
	if _, err := b.ModelSettings(ctx, read); err == nil {
		t.Fatal("stale engine")
	}
}

func TestCustomPickerPreservesIDAndRequiresExactDesktopReadback(t *testing.T) {
	for _, observed := range []string{"magpie-cursor/grok4.7", "hy4", "claude-sonnet-4-6"} {
		t.Run(observed, func(t *testing.T) {
			_, b, v := isolated(t)
			ctx := t.Context()
			v.Models = []session.Model{{ID: "hy4"}, {ID: "deepseek-v4.1-flash-ioa"}, {ID: "magpie-cursor/grok4.7", Name: "private host label"}}
			v.StartModels = v.Models[:1]
			v.ModelState = &modelReport{Model: "hy4", Effort: "high", Writable: true}
			b.handle("/poll", v)
			curr, err := b.ModelSettings(ctx, model.Read{SessionID: v.ID})
			if err != nil || !curr.Writable || curr.Model != "hy4" || !curr.Valid() || len(curr.Models) != 3 {
				t.Fatal(curr, err)
			}
			for _, m := range curr.Models {
				if m.Name != m.ID || len(m.Efforts) != 0 || m.Efforts == nil {
					t.Fatal("leaked label or invented levels", m)
				}
			}
			if opts := b.startOffer(v.Project); len(opts) != 1 || opts[0].ID != "hy4" {
				t.Fatal("custom parent offer", opts)
			}
			change := model.Set{SessionID: v.ID, Model: "magpie-cursor/grok4.7", Revision: curr.Revision}
			done := make(chan error, 1)
			go func() {
				result, err := b.SetModelSettings(ctx, change)
				if err == nil && (result.Model != change.Model || curr.Revision == result.Revision) {
					err = errors.New("unexpected custom readback")
				}
				done <- err
			}()
			cmd := takeCommand(t, b, v)
			if cmd.Op != "desktopModel" || cmd.Previous != "hy4" || cmd.Model != change.Model || cmd.Effort != "" {
				t.Fatal("wrong single-field operation")
			}
			b.mu.Lock()
			v.Key, v.OK = cmd.Key, true
			b.handle("/ack", v)
			v.ModelState = &modelReport{Model: observed, Effort: "high", Writable: true}
			b.handle("/poll", v)
			b.mu.Unlock()
			if err := <-done; (err == nil) != (observed == change.Model) {
				t.Fatal("false switch", err)
			}
		})
	}
}

func TestCustomModelFiltersAndFirstBoundary(t *testing.T) {
	for _, id := range []string{"https://fixture.invalid/v1", "mail@provider", "host.invalid/name", "private/url", "/etc/hosts",
		"../config", "a/b/c", "api_key_xx", "sk-fake-token", "AKIA0000000000000000", "hy4\n", "a\u202eb", "localhost/foo", "github_pat_xx"} {
		if safeModelID(id) {
			t.Fatal("unsafe provider id", id)
		}
	}
	_, b, v := isolated(t)
	v.Models = []session.Model{{ID: "hy4"}, {ID: "magpie-cursor/grok4.7"}}
	v.ModelState = &modelReport{Model: "hy4", Effort: "medium", Writable: true}
	for _, rows := range [][]session.Model{v.Models, v.Models[1:], {{ID: "hy4", Efforts: []string{"low"}}}, {{ID: "claude-sonnet-4-6"}}} {
		v.StartModels = rows
		b.handle("/poll", v)
		if len(b.startOffer(v.Project)) > 0 {
			t.Fatal("guessed arbitrary gateway pricing or levels")
		}
	}
	for _, claim := range []message.Send{
		{SessionID: v.ID, Text: "no", Model: "hy4", Effort: "high"},
		{SessionID: v.ID, Text: "no", Model: "unknown-id"},
		{SessionID: v.ID, Text: "no", Model: "https://fixture.invalid/v1"},
	} {
		if b.Send(t.Context(), claim) == nil {
			t.Fatal("invalid send")
		}
	}
}

func takeCommand(t *testing.T, b *bridge, v event) command {
	t.Helper()
	for range 700 {
		b.mu.Lock()
		job, _ := b.handle("/poll", v).(command)
		b.mu.Unlock()
		if job.Op != "" {
			return job
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("command not dispatched")
	return command{}
}

func TestStartModelParentAndConfirmation(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		_, b, v := isolated(t)
		if slices.Contains(b.Capabilities(), "message.start-options") {
			t.Fatal("legacy offer")
		}
		v.Models = modelSeed()
		v.StartModels = modelSeed()[:1]
		b.handle("/poll", v)
		if len(b.engines[v.ID].startModels) > 0 {
			t.Fatal("start models without an active selection")
		}
		v.ModelState = &modelReport{Model: pinned, Effort: "medium"}
		v.StartModels[0].Efforts = []string{"low", "medium"}
		b.handle("/poll", v)
		page, err := b.List(t.Context(), session.List{Agent: "cc", IncludeStartModels: true})
		if err != nil || len(page.Projects[0].StartModels) != 1 || !slices.Contains(b.Capabilities(), "message.start-options") {
			t.Fatal(page, err)
		}
		if old, _ := b.List(t.Context(), session.List{Agent: "cc"}); old.Projects[0].StartModels != nil {
			t.Fatal("unnegotiated picker")
		}
		q := session.Start{Agent: "cc", Project: v.Project, Text: "new", Model: pinned, Effort: "high"}
		if _, err := b.Start(t.Context(), q); err == nil {
			t.Fatal("raised parent effort")
		}
		q.Effort = "low"
		done := make(chan error, 1)
		go func() { _, err := b.Start(t.Context(), q); done <- err }()
		job := takeCommand(t, b, v)
		if job.ID != v.ID || job.SID != v.SID || job.Model != pinned || job.Effort != q.Effort || job.Project != q.Project {
			t.Fatal("unbound create")
		}
		v.Key, v.OK = job.Key, true
		v.Created = &session.Info{ID: otherID, Project: v.Project, Model: pinned, Effort: q.Effort}
		if mismatch {
			v.Created.Effort = "medium"
		}
		b.mu.Lock()
		b.handle("/ack", v)
		b.mu.Unlock()
		if err := <-done; (err != nil) != mismatch {
			t.Fatal("ignored child setting", err)
		}
		v.SID = "restarted"
		b.engines[v.ID].seen = time.Now().Add(-time.Minute)
		b.handle("/poll", v)
		if _, err := b.Start(t.Context(), q); err == nil {
			t.Fatal("reused parent across engine restart")
		}
	}
}

func initialReport(v event, parent, effort string, ids ...string) event {
	if v.CreateTargets == nil {
		v.CreateTargets = &[]string{v.Project}
	}
	v.ModelState = &modelReport{Model: parent, Effort: effort}
	for _, id := range append([]string{parent}, ids...) {
		v.Models = append(v.Models, session.Model{ID: id, Efforts: slices.Clone(effortLevels)})
		v.StartModels = append(v.StartModels, session.Model{ID: id, Efforts: slices.Clone(effortLevels[:slices.Index(effortLevels, effort)+1])})
	}
	return v
}

func TestOpusStartsSonnetAndVerifiesCanonicalChild(t *testing.T) {
	for _, actual := range []string{"claude-sonnet-5-5", "claude-opus-5-5", "claude-haiku-5-5", "claude-sonnet-private", "sonnet[1m]", "best"} {
		t.Run(actual, func(t *testing.T) {
			_, b, v := isolated(t)
			v = initialReport(v, "claude-opus-5-5", "high", "sonnet", "haiku")
			b.handle("/poll", v)
			page, err := b.List(t.Context(), session.List{Agent: "cc", IncludeStartModels: true})
			if err != nil || len(page.Projects[0].StartModels) != 3 || !offered(page.Projects[0].StartModels, "sonnet", "high") {
				t.Fatal("missing cross-model offer", err, page)
			}
			q := session.Start{Agent: "cc", Project: v.Project, Model: "sonnet", Effort: "medium", Text: "single launch"}
			done := make(chan error, 1)
			go func() {
				info, err := b.Start(t.Context(), q)
				if err == nil && info.Model != actual {
					err = errors.New("lost child model")
				}
				done <- err
			}()
			job := takeCommand(t, b, v)
			if job.Op != "create" || job.Model != "sonnet" || job.Previous != "claude-opus-5-5" || job.PreviousLevel != "high" || job.Text != q.Text {
				t.Fatal("incorrect parent linkage")
			}
			v.Key, v.OK = job.Key, true
			v.Created = &session.Info{ID: otherID, Project: q.Project, Model: actual, Effort: q.Effort}
			b.mu.Lock()
			b.handle("/ack", v)
			b.mu.Unlock()
			if err := <-done; (err == nil) != (actual == "claude-sonnet-5-5") {
				t.Fatal("mismatched child acknowledgement", err)
			}
		})
	}
}

func TestStartOptionsUnionBindsEffortAndLiveParent(t *testing.T) {
	_, b, seed := isolated(t)
	a := initialReport(seed, "claude-opus-5-5", "low", "sonnet", "haiku")
	b.handle("/poll", a)
	info := session.Info{ID: otherID, Project: a.Project}
	raw := event{ID: otherID, Project: a.Project, SID: "second", Self: &info}
	second := initialReport(raw, "claude-opus-4-6", "high", "sonnet")
	b.handle("/poll", second)
	list := func() []session.Model {
		page, err := b.List(t.Context(), session.List{Agent: "cc", IncludeStartModels: true})
		if err != nil {
			t.Fatal(err)
		}
		return page.Projects[0].StartModels
	}
	choices := list()
	if len(choices) != 4 || !offered(choices, "sonnet", "high") || offered(choices, "haiku", "high") || !offered(choices, "haiku", "low") {
		t.Fatal("merged unrelated levels", choices)
	}
	q := session.Start{Agent: "cc", Project: a.Project, Text: "hello", Model: "sonnet", Effort: "high"}
	if b.startParent(q) != otherID {
		t.Fatal("selected low-effort parent")
	}
	q.Effort = "low"
	if b.startParent(q) != a.ID {
		t.Fatal("unexpected first candidate")
	}
	a.Turn = &turn{TID: "busy", State: "running"}
	b.handle("/turn", a)
	if b.startParent(q) != otherID || offered(list(), "haiku", "low") {
		t.Fatal("busy parent included")
	}
	second.ModelState.Effort = "low"
	second.StartModels[0].Efforts = []string{"low"}
	second.StartModels[1].Efforts = []string{"low"}
	b.handle("/poll", second)
	if b.startParent(q) != "" {
		t.Fatal("accepted old parent limit before refresh")
	}
	if !offered(list(), "sonnet", "low") || b.startParent(q) != otherID {
		t.Fatal("fresh limit unavailable")
	}
	b.engines[otherID].seen = time.Now().Add(-time.Minute)
	b.handle("/poll", second)
	if b.startParent(q) != "" {
		t.Fatal("a resumed engine reused the old offer")
	}
}

func TestStartChoicesRejectUphillRoutesAndSiblings(t *testing.T) {
	_, b, v := isolatedScope(t, func(a *Adapter) { a.Projects = append(a.Projects, t.TempDir()) })
	for _, target := range []string{"opus", "claude-opus-5-5", "best", "opusplan", "sonnet[1m]", "fable", "private/id"} {
		b.handle("/poll", initialReport(v, pinned, "medium", target))
		if len(b.startOffer(v.Project)) != 0 {
			t.Fatal("accepted a higher or ambiguous family", target)
		}
	}
	a := initialReport(v, "claude-opus-5-5", "medium", "sonnet")
	a.StartModels[1].Efforts = append(a.StartModels[1].Efforts, "max")
	b.handle("/poll", a)
	if len(b.startOffer(v.Project)) != 0 {
		t.Fatal("accepted excessive effort")
	}
	a = initialReport(v, "claude-opus-5-5", "medium", "sonnet")
	a.Models = a.Models[:1]
	b.handle("/poll", a)
	if len(b.startOffer(v.Project)) != 0 {
		t.Fatal("accepted model not in live picker")
	}
	b.handle("/poll", initialReport(v, "claude-opus-5-5", "medium", "sonnet"))
	if len(b.startOffer(b.cfg.Projects[1].ID)) != 0 {
		t.Fatal("borrowed another project's parent")
	}
}

func TestEmptyProjectUsesAnExplicitDesktopParentForEachCustomID(t *testing.T) {
	_, b, seed := isolatedScope(t, func(a *Adapter) {
		a.Projects = append(a.Projects, t.TempDir(), t.TempDir())
	})
	empty := b.cfg.Projects[2].ID
	other := session.Info{ID: otherID, Project: b.cfg.Projects[1].ID}
	report := func(v event, model string) event {
		v.Models = []session.Model{{ID: model}, {ID: "picker-only"}}
		v.CreateTargets = &[]string{v.Project, empty}
		v.ModelState = &modelReport{Model: model, Effort: "high", StartProjects: []string{v.Project, empty}}
		v.StartModels = v.Models[:1]
		b.handle("/poll", v)
		return v
	}
	first := report(seed, "hy4")
	second := report(event{ID: other.ID, Project: other.Project, SID: "other", Self: &other}, "magpie-cursor/grok4.7")
	list, err := b.List(t.Context(), session.List{Agent: "cc", Project: empty, IncludeStartModels: true})
	if err != nil || len(list.Sessions) != 0 || len(list.Models) != 0 || len(list.Projects) != 1 || len(list.Projects[0].StartModels) != 2 {
		t.Fatal("wrong empty project or inherited session picker", list, err)
	}
	q := session.Start{Agent: "cc", Project: empty, Text: "fresh child"}
	for _, expected := range []event{first, second} {
		q.Model = expected.ModelState.Model
		if b.startParent(q) != expected.ID || !offered(list.Projects[0].StartModels, q.Model, "") {
			t.Fatal("wrong Desktop parent", q.Model)
		}
	}
	for _, wrong := range []string{"picker-only", "unknown", "sonnet"} {
		q.Model = wrong
		if b.startParent(q) != "" {
			t.Fatal("guessed custom provider tier", wrong)
		}
	}
	q.Model = second.ModelState.Model
	second.ModelState.StartProjects = []string{other.Project}
	b.handle("/poll", second)
	if b.startParent(q) != "" || b.canStart(b.live(other.ID), command{Op: "create", Project: empty, Model: q.Model}) {
		t.Fatal("reused a withdrawn target")
	}
	first.ModelState.StartProjects = []string{"unregistered"}
	b.handle("/poll", first)
	if len(b.startOffer(empty)) != 0 || len(b.startOffer("unregistered")) != 0 || len(b.startOffer(first.Project)) != 1 {
		t.Fatal("used an unregistered target or dropped the local one")
	}
}

func TestStartOffersPreferLocalDesktopAndRequireLiveScope(t *testing.T) {
	_, b, seed := isolatedScope(t, func(a *Adapter) { a.Projects = append(a.Projects, t.TempDir()) })
	target := b.cfg.Projects[1].ID
	parent := initialReport(seed, "claude-opus-5-5", "high", "sonnet")
	parent.ModelState.StartProjects = []string{parent.Project, target}
	b.handle("/poll", parent)
	other := session.Info{ID: otherID, Project: target}
	own := initialReport(event{ID: other.ID, Project: target, SID: "local", Self: &other}, "claude-opus-4-6", "medium", "sonnet")
	b.handle("/poll", own)
	options := b.startOffer(target)
	q := session.Start{Agent: "cc", Project: target, Text: "new", Model: "sonnet", Effort: "medium"}
	if !offered(options, q.Model, "high") || b.startParent(q) != other.ID {
		t.Fatal("expected own parent to win")
	}
	q.Effort = "high"
	if b.startParent(q) != parent.ID {
		t.Fatal("missing higher supported level")
	}
	parent.Turn = &turn{TID: "busy", State: "running"}
	b.handle("/turn", parent)
	if b.startParent(q) != "" || offered(b.startOffer(target), q.Model, q.Effort) {
		t.Fatal("borrowed a busy parent")
	}
}

func TestDesktopModeOfferAndIndependentReadback(t *testing.T) {
	for _, scenario := range []string{"disabled", "confirmed", "refused", "unconfirmed", "stale", "changed-options"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := isolatedScope(t, func(a *Adapter) { a.PermissionSwitch = true; a.DesktopModes = scenario != "disabled" })
			v.Mode = modeSample("default", 3)
			v.Mode.Desktop = []string{"acceptEdits", "default", "unknown", "custom", "dontAsk", "acceptEdits"}
			b.handle("/poll", v)
			s, err := b.Permissions(t.Context(), permission.Read{SessionID: v.ID})
			if err != nil || !s.Valid() {
				t.Fatal(s, err)
			}
			if scenario == "disabled" {
				if len(s.Choices) != 0 {
					t.Fatal("legacy opt-in gained permission")
				}
				return
			}
			if !slices.Equal(s.Choices, []string{"acceptEdits"}) {
				t.Fatal(s)
			}
			q := permission.Set{SessionID: v.ID, Mode: "acceptEdits", Revision: s.Revision}
			if scenario == "stale" || scenario == "changed-options" {
				if scenario == "stale" {
					*v.Mode.Version = 4
				} else {
					v.Mode.Desktop = append(v.Mode.Desktop, "auto")
				}
				b.handle("/poll", v)
				if _, err := b.SetPermissions(t.Context(), q); err == nil {
					t.Fatal("stale request")
				}
				return
			}
			done := make(chan error, 1)
			go func() { _, err := b.SetPermissions(t.Context(), q); done <- err }()
			job := takeCommand(t, b, v)
			if job.Op != "desktopMode" || job.Mode != "acceptEdits" || job.Version != 3 {
				t.Fatal("wrong target")
			}
			v.Key, v.OK = job.Key, scenario != "refused"
			b.mu.Lock()
			b.handle("/ack", v)
			if scenario == "confirmed" {
				v.Mode = modeSample("acceptEdits", 4)
			}
			b.handle("/poll", v)
			b.mu.Unlock()
			err = <-done
			if (err == nil) != (scenario == "confirmed") || errors.Is(err, agents.ErrDesktopConfirmation) != (scenario == "unconfirmed") {
				t.Fatal("false acknowledgement", err)
			}
			if _, err := b.SetPermissions(t.Context(), q); err == nil {
				t.Fatal("replayed native card")
			}
		})
	}
}

func TestSingleModelCanStillChangeEffort(t *testing.T) {
	_, b, v := isolated(t)
	v.Models = modelSeed()[:1]
	v.ModelState = &modelReport{Model: pinned, Effort: "high", Writable: true}
	b.handle("/poll", v)
	out, err := b.ModelSettings(t.Context(), model.Read{SessionID: v.ID})
	if err != nil || !out.Writable || !out.Valid() || !b.engines[v.ID].canSelect(command{ticket: out.Revision, Model: pinned, Effort: "low"}) {
		t.Fatal(out, err)
	}
}

func TestLargePickerDoesNotDisplaceSessions(t *testing.T) {
	var options []session.Model
	for i := 0; i < 180; i++ {
		options = append(options, session.Model{ID: fmt.Sprintf("vendor/deploy-%d", i), Name: "Example", Efforts: effortLevels})
	}
	page := session.Snapshot{Agent: "cc", Sessions: []session.Info{{ID: "existing"}}}
	for i := 0; i < 60; i++ {
		page.Projects = append(page.Projects, session.Project{ID: fmt.Sprintf("project-%d", i), CanCreate: true, StartModels: options})
	}
	fitStartMenus(&page)
	if len(page.Sessions) != 1 || len(page.Projects) != 60 {
		t.Fatal("lost desktop inventory")
	}
	for _, p := range page.Projects {
		if !p.CanCreate || p.StartModels != nil {
			t.Fatal("failed to defer oversized picker")
		}
	}
	page.Projects = page.Projects[:1]
	page.Projects[0].StartModels = options
	fitStartMenus(&page)
	if len(page.Projects[0].StartModels) != len(options) {
		t.Fatal("lost targeted picker")
	}
}
