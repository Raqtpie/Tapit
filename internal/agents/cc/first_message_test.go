//go:build !windows

package cc

import (
	"context"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestDesktopIndependentFirstEffort(t *testing.T) {
	for _, user := range []bool{false, true} {
		_, b, v := isolatedScope(t, func(a *Adapter) { a.UserPlugin = user })
		const source, target = "workbuddy/claude-sonnet-5", "vendor/claude-sonnet-5-5"
		v.Models = []session.Model{{ID: source, Efforts: []string{"low", "high"}}, {ID: target, Efforts: []string{"low"}}}
		v.ModelState = &modelReport{Model: source, FirstGate: true, StartExtra: "high"}
		v.CreateTargets = &[]string{v.Project}
		v.StartModels = []session.Model{{ID: target, Efforts: []string{"high"}}}
		b.handle("/poll", v)
		e := b.live(v.ID)
		if e.allows(target, "high") || offered(e.startModels, target, "high") != user || e.selection.Effort != "" {
			t.Fatal("mixed an inherited session level with a new target")
		}
		for _, bad := range []session.Model{{ID: target, Efforts: []string{"max"}}, {ID: "not-in-menu"}, {ID: source, Efforts: []string{"medium"}}} {
			v.StartModels = []session.Model{bad}
			b.handle("/poll", v)
			if len(e.startModels) != 0 {
				t.Fatal("expanded menu", bad)
			}
		}
	}
}

func TestFirstMessageBindsDesktopChildBeforeDispatch(t *testing.T) {
	for _, scenario := range []string{"confirmed", "gateway", "turn-level", "cancelled", "timeout", "replaced", "withdrawn"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := isolatedScope(t, func(a *Adapter) {
				a.UserPlugin = true
				a.Projects = append(a.Projects, t.TempDir())
			})
			project := b.cfg.Projects[1].ID
			q := session.Start{Agent: "cc", Project: project, Text: "first exact message", Model: "vendor/claude-opus-5-5", Effort: "max"}
			v.Models = []session.Model{{ID: "workbuddy/claude-sonnet-5"}, {ID: q.Model, Efforts: []string{"low", "max"}}}
			v.ModelState = &modelReport{Model: v.Models[0].ID, StartProjects: []string{project}, FirstGate: true}
			expectedFields := 2
			if scenario == "gateway" || scenario == "turn-level" {
				const alias = "mythos-magpie-1234567890[1m]"
				deployment := "vendor/claude-opus-5-5[1m]"
				if scenario == "turn-level" {
					deployment = "mythos-magpie-1234567891[1m]"
				}
				q.Model, v.Models[1].ID = deployment, deployment
				v.Models[0].ID, v.ModelState.Model = alias, alias
				v.GatewayLevels = []string{deployment}
				until := time.Now().Add(time.Hour)
				b.magpie = magpieCatalog{
					next:    until,
					watches: map[string]magpieWatch{alias: {next: until, expires: until}, deployment: {next: until, expires: until}},
					cache:   map[string]magpieEntry{alias: {ID: "vendor/current"}, deployment: {ID: "vendor/claude-opus-5.5", Levels: []string{"max"}}},
				}
				expectedFields++
			}
			v.CreateTargets = &[]string{project}
			v.StartModels = v.Models
			call := func(op string, value event) any {
				b.mu.Lock()
				defer b.mu.Unlock()
				return b.handle(op, value)
			}
			call("/poll", v)
			page, err := b.List(t.Context(), session.List{Agent: "cc", Project: project, IncludeStartModels: true})
			if err != nil || len(page.Projects) != 1 || !offered(page.Projects[0].StartModels, q.Model, q.Effort) {
				t.Fatal("missing independent offer", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				c, err := b.Start(ctx, q)
				if err == nil && (c.Model != q.Model || c.Effort != q.Effort || c.Project != project || c.ID != otherID) {
					t.Error("wrong child")
				}
				done <- err
			}()
			if scenario == "withdrawn" {
				v.ModelState.FirstGate = false
				call("/poll", v)
				cancel()
				if <-done == nil {
					t.Fatal("used a stale offer")
				}
				return
			}
			job := takeCommand(t, b, v)
			if !job.FirstGate || job.Text != "" || job.FirstTitle != "" || job.Op != "create" || job.Model != q.Model || job.Project != project {
				t.Fatal("body or title escaped to the parent, or no gate")
			}
			child := event{ID: otherID, SID: "child", Project: project, Key: job.Key}
			if pending, ok := call("/first/claim", child).(map[string]any); !ok || pending["wait"] != true || pending["remainingMs"].(int64) <= 0 || pending["remainingMs"].(int64) > 16000 {
				t.Fatal("early arrival")
			}
			v.Key, v.OK = job.Key, true
			v.Created = &session.Info{ID: otherID, Project: project}
			if call("/ack", v) == nil || call("/ack", v) != nil {
				t.Fatal("parent confirmation must be unique")
			}
			for _, invalid := range []event{
				{ID: v.ID, SID: "other", Project: project, Key: job.Key},
				{ID: otherID, SID: v.SID, Project: project, Key: job.Key},
				{ID: otherID, SID: "child", Project: v.Project, Key: job.Key},
				{ID: otherID, SID: "child", Project: project, Key: "unrelated"},
			} {
				if call("/first/claim", invalid) != nil {
					t.Fatal("accepted a foreign child")
				}
			}
			pick, ok := call("/first/claim", child).(map[string]string)
			if !ok || len(pick) != expectedFields || pick["model"] != q.Model || pick["effort"] != q.Effort || call("/first/claim", child) != nil {
				t.Fatal("claim leaked text or replayed")
			}
			if (scenario == "gateway" || scenario == "turn-level") && pick["gateway"] != q.Model {
				t.Fatal("the child did not get the verified deployment ID")
			}
			child.ModelState = &modelReport{Model: q.Model, Effort: "low"}
			if call("/first/release", child) != nil {
				t.Fatal("ignored wrong effort")
			}
			child.TurnEffort = "high"
			if call("/first/release", child) != nil {
				t.Fatal("accepted an unrequested turn effort")
			}
			child.TurnEffort = ""
			child.ModelState = &modelReport{Model: q.Model, Effort: q.Effort}
			if scenario == "turn-level" {
				child.ModelState.Effort = "high"
				child.TurnEffort = q.Effort
			}
			wrong := child
			wrong.SID = "replacement"
			if call("/first/release", wrong) != nil || call("/first/step", child) != nil {
				t.Fatal("stale or out of order")
			}
			switch scenario {
			case "timeout":
				cancel()
			case "cancelled":
				if call("/first/cancel", child) == nil {
					t.Fatal("cancellation lost")
				}
			case "replaced":
				wrong.Self = v.Created
				call("/poll", wrong)
				if call("/first/release", child) != nil {
					t.Fatal("released to the retired engine")
				}
				cancel()
			default:
				payload, ok := call("/first/release", child).(map[string]string)
				if !ok || payload["text"] != q.Text || call("/first/release", child) != nil {
					t.Fatal("not released exactly once")
				}
				if call("/first/step", child) != nil {
					t.Fatal("missing turn")
				}
				child.Turn = &turn{TID: "one", State: "running", Step: -1}
				if call("/turn", child) == nil {
					t.Fatal("lost first turn before initial poll")
				}
				child.TID = "different"
				if call("/first/step", child) != nil {
					t.Fatal("wrong turn")
				}
				child.TID = "one"
				child.ModelState = &modelReport{Model: "sonnet", Effort: q.Effort}
				if call("/first/step", child) != nil {
					t.Fatal("accepted the wrong model")
				}
				child.ModelState = &modelReport{Model: q.Model, Effort: q.Effort}
				if scenario == "turn-level" {
					if call("/first/step", child) != nil {
						t.Fatal("accepted a concurrent change to the native setting")
					}
					child.ModelState.Effort = "high"
				}
				if call("/first/step", child) == nil {
					t.Fatal("first step not acknowledged")
				}
			}
			confirmed := scenario == "confirmed" || scenario == "gateway" || scenario == "turn-level"
			if err := <-done; (err == nil) != confirmed {
				t.Fatal("incorrect client receipt", err)
			}
			want := CreationAttempts{Dispatched: 1, FirstGate: 1, Child: 1, Claimed: 1}
			if confirmed {
				want.Released, want.Confirmed = 1, 1
			} else {
				want.Unconfirmed = 1
			}
			if got := b.creationReport().Attempts; got == nil || *got != want {
				t.Fatalf("unexpected creation counters: %+v, want %+v", got, want)
			}
			for _, op := range []string{"claim", "release", "cancel", "step"} {
				if call("/first/"+op, child) != nil {
					t.Fatal("replayed", op)
				}
			}
		})
	}
}
