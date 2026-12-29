//go:build !windows

package cc

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"tapit/protocol/session"
)

func testPanel(t *testing.T, stale string) (session.Panel, error) {
	t.Helper()
	f := newHistoryFixture(t)
	f.v.CanPanel = true
	b := f.b
	b.cfg.Projects[0].Path = "/work/lab"
	b.cfg.Projects = append(b.cfg.Projects, project{ID: session.GeneralProject, Path: "/work/other"})
	b.handle("/poll", f.v)
	target := session.Info{ID: otherID, Project: session.GeneralProject, Title: "Other"}
	if b.bindEngine(target, "other-engine") == nil {
		t.Fatal("no target")
	}
	q := session.PanelRead{SessionID: chatID, Project: f.v.Project}
	var out session.Panel
	var err error
	done := make(chan struct{})
	go func() { out, err = b.Panel(t.Context(), q); close(done) }()
	synctest.Wait()
	cmd := f.take("panel")
	if cmd.ID != chatID || cmd.Project != q.Project || cmd.InputImages || cmd.Text != "" {
		t.Fatalf("not a scoped metadata read %+v", cmd)
	}
	ack := f.v
	ack.OK, ack.Key = true, cmd.Key
	ack.Panel = &panelReport{Root: "/work/lab", Relations: []panelRelation{{desktopCatalogRow: desktopCatalogRow{ID: otherID, CWD: "/work/other"}, SID: "other-engine", Kind: "child", Parent: chatID}},
		Items: []panelObservation{{Kind: "task", Key: "t", Status: "completed", Title: "Done"}}}
	b.mu.Lock()
	switch stale {
	case "registration":
		b.engines[chatID].startEpoch = "replacement"
	case "new-turn":
		b.engines[chatID].current.TID = "next"
	case "root":
		ack.Panel.Root = "/work/other"
	case "retired":
		b.engines[chatID].canPanel = false
	case "target-replaced":
		b.engines[otherID].sid = "replacement"
	}
	b.handle("/ack", ack)
	b.mu.Unlock()
	synctest.Wait()
	<-done
	return out, err
}

func TestPanelRequiresSameBindingAndIndependentTarget(t *testing.T) {
	for _, change := range []string{"", "target-replaced", "registration", "new-turn", "root", "retired"} {
		t.Run("change-"+change, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				out, err := testPanel(t, change)
				if change != "" && change != "target-replaced" {
					if !errors.Is(err, errInactive) || len(out.Items) != 0 {
						t.Fatalf("stale read %+v %v", out, err)
					}
					return
				}
				if err != nil || !out.Valid() || len(out.Items) != 3 {
					t.Fatalf("read %+v %v", out, err)
				}
				r := out.Items[0]
				if change == "target-replaced" {
					if r.CanOpen || r.CanSend || r.SessionID != "" || r.Project != "" {
						t.Fatal("stale target address", r)
					}
				} else if !r.CanOpen || !r.CanSend || r.SessionID != otherID || r.Project != session.GeneralProject || r.Kind != "child" || r.Status != "attached" {
					t.Fatal("wrong target", r)
				}
			})
		})
	}
}

func TestPanelReadDoesNotWakeOrQueueUnauthorizedReads(t *testing.T) {
	f := newHistoryFixture(t)
	for _, q := range []session.PanelRead{{SessionID: otherID, Project: f.v.Project}, {SessionID: chatID, Project: "elsewhere"}, {SessionID: chatID, Project: f.v.Project}} {
		if _, err := f.b.Panel(t.Context(), q); !errors.Is(err, errInactive) {
			t.Fatal("wrong project or unsupported Mod accepted")
		}
	}
	if e := f.b.engines[chatID]; e.history != nil || e.job != nil || len(f.b.opening) != 0 {
		t.Fatal("read scheduled a write, wake or history query")
	}
}

func emptyPanel(redact bool) *panelBuilder {
	return &panelBuilder{Panel: session.Panel{SessionID: chatID, Project: "project", Items: []session.PanelItem{}}, seen: map[string]bool{}, redact: redact}
}

func TestPanelRejectsUntrustedRelationsAndMetadata(t *testing.T) {
	f := newHistoryFixture(t)
	b := f.b
	b.cfg.Projects[0].Path = "/work/lab"
	b.insert(session.Info{ID: otherID, Project: f.v.Project, Title: "Other"})
	rel := panelRelation{desktopCatalogRow: desktopCatalogRow{ID: otherID, CWD: "/work/lab"}, Kind: "side", Parent: chatID}
	for _, bad := range []func(*panelRelation){
		func(v *panelRelation) { v.CWD = "/elsewhere" }, func(v *panelRelation) { v.Remote = true }, func(v *panelRelation) { v.Archived = true },
		func(v *panelRelation) { v.ID = chatID }, func(v *panelRelation) { v.Kind = "agent" }, func(v *panelRelation) { v.Parent = otherID },
		func(v *panelRelation) { v.WorktreePath = "/other" }, func(v *panelRelation) { v.OriginCWD = "/other" },
	} {
		r := rel
		bad(&r)
		p := emptyPanel(false)
		p.relations(b, []panelRelation{r})
		if len(p.Items) != 0 {
			t.Fatal("unsafe target", p.Items)
		}
	}
	p := emptyPanel(false)
	p.relations(b, []panelRelation{rel, rel})
	if len(p.Items) != 0 {
		t.Fatal("duplicate target")
	}
	p.relations(b, []panelRelation{rel})
	raw, _ := json.Marshal(p.Items)
	if len(p.Items) != 1 || p.Items[0].CanOpen || p.Items[0].CanSend || strings.Contains(string(raw), otherID) {
		t.Fatal("offline endpoint leaked", p.Items)
	}
	parent := rel
	parent.Kind, parent.Parent = "parent", otherID
	b.bindEngine(b.index[otherID], "other")
	b.engines[otherID].current.State = "running"
	p.relations(b, []panelRelation{parent})
	if !p.Items[1].CanOpen || p.Items[1].CanSend || p.Items[1].SessionID != otherID {
		t.Fatal("busy parent", p.Items)
	}
	b.engines[otherID].seen = time.Now().Add(-engineTTL - time.Second)
	p = emptyPanel(false)
	p.relations(b, []panelRelation{parent})
	if p.Items[0].CanOpen {
		t.Fatal("expired endpoint")
	}
}

func TestPanelMetadataIsBoundedAndDisplayOnly(t *testing.T) {
	p := emptyPanel(false)
	for _, item := range []panelObservation{
		{Kind: "pr", URL: "https://github.com/org/repo/pull/12", Status: "merged-event"},
		{Kind: "pr", URL: "https://github.com/org/repo/pull/12", Status: "mentioned"},
		{Kind: "pr", URL: "https://github.com/org/other/pull/12", Status: "merged"},
		{Kind: "issue", URL: "https://github.com/org/repo/issues/12"},
		{Kind: "agent", Key: "internal-id", Title: "Checks", Status: "running", Detail: "token=secrets"},
		{Kind: "memory", Key: "2", Title: "Project"},
		{Kind: "web", URL: "https://example.com"},
		{Kind: "file", Title: "docs/readme.md"},
		{Kind: "child", Title: "fake"},
		{Kind: "pr", URL: "https://github.com.other.com/org/repo/pull/12"},
		{Kind: "pr", URL: "https://github.com/org/repo/pull/12?secret=ignored"},
		{Kind: "web", URL: "http://office.local"},
		{Kind: "web", URL: "https://127.0.0.1"},
		{Kind: "file", Title: "../forbidden"},
		{Kind: "file", Title: ".env"},
	} {
		p.observation(item)
	}
	if !p.Valid() || len(p.Items) != 7 || p.Items[0].Status != "merged-event" || p.Items[1].Status != "mentioned" || p.Items[2].Kind != "source" {
		t.Fatal("bad metadata", p.Items)
	}
	raw, _ := json.Marshal(p)
	for _, word := range []string{"secrets", "internal-id", "forbidden", "other.com", "secret=", "can_open", "can_send"} {
		if strings.Contains(string(raw), word) {
			t.Fatalf("unexpected %q in panel", word)
		}
	}
	p = emptyPanel(true)
	p.observation(panelObservation{Kind: "pr", URL: "https://github.com/org/repo/pull/12"})
	p.observation(panelObservation{Kind: "agent", Title: "private", Key: "agent-1", Detail: "private"})
	if len(p.Items) != 1 || p.Items[0].Title != "Agent" || p.Items[0].Detail != "" {
		t.Fatal("redaction", p.Items)
	}
	p = emptyPanel(false)
	for i := range 300 {
		p.add(string(rune(i+1)), session.PanelItem{Kind: "task", Title: strings.Repeat("内", 168)})
	}
	raw, _ = json.Marshal(p)
	if !p.Incomplete || len(raw) > 60000 || !p.Valid() {
		t.Fatal("oversized frame")
	}
}

func TestPanelWorktreeMetadataOnlyForKnownRoots(t *testing.T) {
	f := newHistoryFixture(t)
	f.b.cfg.Projects[0].Path = "/work/lab"
	p := emptyPanel(false)
	p.copies(f.b, "/work/lab", []panelCopy{{Path: "/work/lab", Branch: "feature/main"}, {Path: "/work/secret", Branch: "private"}})
	if !p.Valid() || len(p.Items) != 3 || p.Items[1].Kind != "branch" || p.Items[1].Title != "feature/main" || p.Items[2].Kind != "worktree" || p.Items[2].Branch != "feature/main" {
		t.Fatal(p.Items)
	}
	raw, _ := json.Marshal(p.Items)
	if strings.Contains(string(raw), "/work/") || strings.Contains(string(raw), "private") {
		t.Fatal("private copy exposed")
	}
	p = emptyPanel(true)
	p.copies(f.b, "/work/lab", []panelCopy{{Path: "/work/lab", Branch: "feature/main"}})
	if len(p.Items) != 1 || p.Items[0].Title != "本地项目" {
		t.Fatal("redacted copy names exposed")
	}
}

func TestBtwUsesParentPanelWithoutLosingTheAuthorizedTarget(t *testing.T) {
	f := newHistoryFixture(t)
	b := f.b
	b.cfg.Projects[0].Path = "/work/lab"
	f.v.CanPanel, f.v.CatalogV2 = true, true
	b.handle("/poll", f.v)
	f.v.Rows = []session.Info{*f.v.Self, {ID: otherID, Project: f.v.Project, Title: "Side"}}
	f.v.SideChats = []desktopSide{{ID: otherID, Parent: chatID}}
	list := func(want int) {
		t.Helper()
		if b.handle("/index", f.v) == nil {
			t.Fatal("missing index")
		}
		out, err := b.List(t.Context(), session.List{Agent: "cc"})
		if err != nil || len(out.Sessions) != want || out.Sessions[0].ID != chatID || b.index[otherID].Project != f.v.Project {
			t.Fatalf("wrong root list %+v %v", out.Sessions, err)
		}
	}
	list(1)
	snapshot := f.v.SideChats
	f.v.SideChats = nil
	list(1)
	f.v.SideChats = snapshot
	side := panelRelation{desktopCatalogRow: desktopCatalogRow{ID: otherID, CWD: "/work/lab"}, Kind: "side", Parent: chatID}
	p := emptyPanel(false)
	p.relations(b, []panelRelation{side})
	if len(p.Items) != 1 || !p.Items[0].CanOpen || p.Items[0].CanSend || p.Items[0].Status != "notLoaded" || len(b.opening) != 0 {
		t.Fatal("listing should not wake or grant write", p.Items)
	}
	if b.bindEngine(b.index[otherID], "child") == nil {
		t.Fatal("failed to bind")
	}
	p = emptyPanel(false)
	p.relations(b, []panelRelation{side})
	if len(p.Items) != 1 || !p.Items[0].CanSend || p.Items[0].SessionID != otherID {
		t.Fatal(p.Items)
	}
	f.v.CatalogV2 = false
	b.handle("/poll", f.v)
	list(2)
	f.v.CatalogV2 = true
	b.handle("/poll", f.v)
	f.v.SideChats = append(f.v.SideChats, desktopSide{ID: chatID, Parent: otherID})
	list(2)
	f.v.SideChats = []desktopSide{}
	list(2)
}
