//go:build darwin || linux

package cc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

// Different parent menus share one combination and each has a unique ID.
func startPair(t *testing.T) (*bridge, event, event, session.Start) {
	t.Helper()
	_, b, a := isolatedScope(t, func(opt *Adapter) {
		opt.UserPlugin = true
		opt.Projects = append(opt.Projects, t.TempDir())
	})
	second := session.Info{ID: otherID, Project: b.cfg.Projects[1].ID}
	z := event{ID: second.ID, SID: "engine-two", Project: second.Project, Self: &second}
	q := session.Start{Agent: "cc", Project: a.Project, Text: "first message", Model: "vendor/claude-opus-5-5", Effort: "high"}
	for _, v := range []*event{&a, &z} {
		provider := "vendor/claude-sonnet-5"
		if v == &z {
			provider = "team/hy4"
		}
		v.Models = []session.Model{{ID: provider}, {ID: q.Model, Efforts: []string{"low", q.Effort}}}
		v.StartModels = v.Models
		v.CreateTargets = &[]string{a.Project, z.Project}
		v.ModelState = &modelReport{Model: provider, FirstGate: true, StartProjects: *v.CreateTargets}
		v.Mode = modeSample("default", 2)
		if b.dispatch("/poll", *v) == nil {
			t.Fatal("could not bind test parent")
		}
	}
	pickerForStart(t, b, q)
	return b, a, z, q
}

func pickerForStart(t *testing.T, b *bridge, q session.Start) session.Project {
	t.Helper()
	page, err := b.List(t.Context(), session.List{Agent: "cc", Project: q.Project, IncludeStartModels: true})
	if err != nil || len(page.Projects) != 1 || !page.Projects[0].CanCreate || !offered(page.Projects[0].StartModels, q.Model, q.Effort) {
		t.Fatal("missing live offer", err)
	}
	return page.Projects[0]
}

func queueStart(t *testing.T, b *bridge, q session.Start, id string) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() {
		info, err := b.Start(ctx, q)
		if err == nil && (info.ID == "" || info.Project != q.Project || info.Model != q.Model || info.Effort != q.Effort) {
			err = errors.New("wrong child response")
		}
		done <- err
	}()
	for deadline := time.Now().Add(2 * time.Second); ; {
		b.mu.Lock()
		queued := b.engines[id] != nil && b.engines[id].job != nil
		b.mu.Unlock()
		if queued {
			return cancel, done
		}
		select {
		case err := <-done:
			t.Fatal("unexpected preflight refusal", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("no queued create")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestDesktopStartSurvivesConcurrentPickerAndPartialIndex(t *testing.T) {
	b, a, z, q := startPair(t)
	_, done := queueStart(t, b, q, a.ID)
	// A second reader must not borrow the occupied parent. It still gets
	// the overlapping model through its independently authorized sibling.
	p := pickerForStart(t, b, q)
	if offered(p.StartModels, a.ModelState.Model, "") || b.startParent(q) != z.ID {
		t.Fatal("busy parent offered twice")
	}
	job, ok := b.dispatch("/poll", a).(command)
	if !ok || job.ID != a.ID || job.Op != "create" || !job.FirstGate || job.Text != "" {
		t.Fatal("a list read invalidated or redirected the queued command")
	}
	child := event{ID: "local_" + uuid.NewString(), SID: uuid.NewString(), Key: job.Key, Project: q.Project}
	wait, ok := b.dispatch("/first/claim", child).(map[string]any)
	if !ok || wait["wait"] != true || wait["remainingMs"].(int64) <= 0 || wait["remainingMs"].(int64) > 4000 {
		t.Fatal("wrong claim deadline")
	}
	// A slow creation can outlast one index cycle from another engine.
	// Keep only its original receipt channel, without reviving the parent.
	b.mu.Lock()
	b.engines[a.ID].seen = time.Now().Add(-2 * engineTTL)
	b.mu.Unlock()
	z.Rows = []session.Info{*z.Self}
	if b.dispatch("/index", z) == nil || b.live(a.ID) != nil {
		t.Fatal("stale parent became live")
	}
	a.Key, a.OK, a.Created = job.Key, true, &session.Info{ID: child.ID, Project: child.Project}
	if b.dispatch("/ack", a) == nil || b.dispatch("/first/claim", child) == nil {
		t.Fatal("slow parent lost its receipt")
	}
	child.ModelState = &modelReport{Model: q.Model, Effort: q.Effort}
	body, ok := b.dispatch("/first/release", child).(map[string]string)
	if !ok || body["text"] != q.Text {
		t.Fatal("lost release")
	}
	child.TID = "new"
	child.Turn = &turn{TID: child.TID, State: "running"}
	if b.dispatch("/turn", child) == nil || b.dispatch("/first/step", child) == nil {
		t.Fatal("lost child confirmation")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b.dispatch("/first/release", child) != nil {
		t.Fatal("replayed first message")
	}
}

func TestDesktopStartStableRouting(t *testing.T) {
	b, a, z, q := startPair(t)
	for _, seed := range []event{z, a, z, a} {
		peer := a
		if seed.ID == a.ID {
			peer = z
		}
		seed.Rows = []session.Info{*seed.Self, *peer.Self}
		b.dispatch("/index", seed)
		p := pickerForStart(t, b, q)
		if len(p.StartModels) != 3 || b.creationHost(q.Project) != a.ID || b.startParent(q) != a.ID {
			t.Fatal("reporter changed the parent or menu union")
		}
	}
	// Both can start this particular model. A freshly verified offer on
	// the sibling must win over direct creation without first-turn checks.
	a.Models = []session.Model{{ID: q.Model, Efforts: []string{q.Effort}}}
	a.StartModels = a.Models
	a.ModelState = &modelReport{Model: q.Model, Effort: q.Effort, StartProjects: *a.CreateTargets}
	b.dispatch("/poll", a)
	pickerForStart(t, b, q)
	if b.startParent(q) != z.ID {
		t.Fatal("skipped the available first-turn gate")
	}
	// Direct creation is still an option for an explicitly offered model
	// if there is no verified alternative.
	z.CreateTargets = &[]string{}
	b.dispatch("/poll", z)
	if b.startParent(q) != a.ID {
		t.Fatal("lost a supported direct pick")
	}
}

func TestDesktopStartUndispatchedBoundary(t *testing.T) {
	for _, why := range []string{"before-cancel", "stale-selection", "withdrawn-target", "new-epoch", "mode", "missing-mode", "gate", "changed-source", "changed-target", "running", "taken-cancel", "negative-ack", "lost-parent"} {
		t.Run(why, func(t *testing.T) {
			b, a, z, q := startPair(t)
			if why == "changed-source" || why == "changed-target" {
				z.CreateTargets = &[]string{}
				b.dispatch("/poll", z)
				q.Project = z.Project
				pickerForStart(t, b, q)
			}
			cancel, done := queueStart(t, b, q, a.ID)
			taken := why == "taken-cancel" || why == "negative-ack" || why == "lost-parent"
			switch why {
			case "before-cancel":
				cancel()
			case "stale-selection":
				a.StartModels = a.StartModels[:1]
			case "withdrawn-target":
				a.CreateTargets = &[]string{}
			case "new-epoch":
				b.mu.Lock()
				b.engines[a.ID].seen = time.Now().Add(-2 * engineTTL)
				b.mu.Unlock()
			case "mode":
				a.Mode = modeSample("acceptEdits", 3)
			case "missing-mode":
				a.Mode = nil
			case "gate":
				a.ModelState.FirstGate = false
			case "changed-source", "changed-target":
				root := b.cfg.Projects[0].Path
				if why == "changed-target" {
					root = b.cfg.Projects[1].Path
				}
				if err := os.Rename(root, root+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
			case "running":
				a.Turn = &turn{TID: "new", State: "running"}
			}
			job, ok := b.dispatch("/poll", a).(command)
			if ok != taken {
				t.Fatalf("wrong handoff: %v", ok)
			}
			switch why {
			case "taken-cancel":
				cancel()
			case "negative-ack":
				a.Key, a.NotSubmitted = job.Key, true
				if b.dispatch("/ack", a) == nil {
					t.Fatal("ack refused")
				}
			case "lost-parent":
				b.mu.Lock()
				b.engines[a.ID].clear()
				b.mu.Unlock()
			}
			if err := <-done; err == nil || errors.Is(err, agents.ErrStartNotDispatched) == taken {
				t.Fatalf("wrong delivery status: %v", err)
			}
			if _, ok := b.dispatch("/poll", z).(command); ok {
				t.Fatal("replayed through another parent")
			}
		})
	}
}

func TestDesktopStartPrefersMainWorkspace(t *testing.T) {
	_, b, home := discoveryRegistration(t, false, true)
	root := filepath.Join(home, "one/repo")
	checkout := testCheckout(t, root, filepath.Join(home, "external/checkout"))
	var target, main string
	for _, path := range []string{checkout, root} {
		v := discoveryEvent(path)
		v.DesktopRows = []desktopCatalogRow{{ID: v.ID, CWD: path}}
		target = catalogReport(t, b, v)[v.ID]
		v.Project = target
		v.Self = &session.Info{ID: v.ID, Project: target}
		v.CreateTargets = &[]string{target}
		v = initialReport(v, "claude-opus-5-5", "high", "sonnet")
		if b.dispatch("/poll", v) == nil {
			t.Fatal("no binding")
		}
		if path == root {
			main = v.ID
		}
	}
	q := session.Start{Agent: "cc", Project: target, Model: "sonnet", Effort: "high", Text: "one"}
	pickerForStart(t, b, q)
	if b.creationHost(target) != main || b.startParent(q) != main {
		t.Fatal("preferred checkout over target root")
	}
	q.Model = "unavailable"
	if _, err := b.Start(t.Context(), q); !errors.Is(err, agents.ErrStartNotDispatched) {
		t.Fatal("missing pre-dispatch status")
	}
}
