package codex

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

// The model is held at the first request. A second native client verifies
// the live policy before a response, then checks the final native catalog.
func TestIsolatedCodexStartAndManage(t *testing.T) {
	release := make(chan struct{})
	ctx, c, peer, requests := isolatedCatalogServer(t, "TAPIT_CODEX_MANAGE_CLI", release)
	defer close(release)
	p := c.cfg.Projects[0]
	if !c.management {
		t.Fatal("expected native management")
	}
	modes := []string{"on-request", "approve-for-me", "full-access"}
	list := func() session.Snapshot {
		t.Helper()
		view, e := c.List(ctx, session.List{Agent: "codex", IncludeActivity: true})
		if e != nil || !view.Valid() || len(view.Projects) != 1 {
			t.Fatal("list", e)
		}
		return view
	}
	for i := range 2 {
		if i == 1 {
			c.cfg.PermissionSwitch = true
		}
		if got := list().Projects[0].StartPermissions; (i == 0 && len(got) != 0) || (i == 1 && !slices.Equal(got, modes[:2])) {
			t.Fatal("wrong start options", got)
		}
		if _, e := c.Start(ctx, session.Start{Agent: "codex", Project: p.ID, Text: "must not go", Permission: modes[i*2]}); !errors.Is(e, agents.ErrStartNotDispatched) {
			t.Fatal("switch bypassed", e)
		}
	}
	c.cfg.FullAccess = true
	catalog := list()
	if len(catalog.Sessions) != 0 || len(requests) != 0 || !slices.Equal(catalog.Projects[0].StartPermissions, modes) {
		t.Fatal("unexpected initial catalog")
	}
	var model, effort string
	for _, m := range catalog.Models {
		if m.Fast && len(m.Efforts) > 0 {
			model, effort = m.ID, m.Efforts[0]
			break
		}
	}
	if model == "" {
		t.Fatal("missing priority model")
	}
	fast := true
	for i, mode := range modes {
		q := session.Start{Agent: "codex", Project: p.ID, Text: "isolated first message " + mode, Permission: mode, Model: model, Effort: effort, Fast: &fast}
		info, e := c.Start(ctx, q)
		if e != nil || !info.Created || info.CanArchive || info.CanDelete {
			t.Fatal("start", mode, e)
		}
		select {
		case req := <-requests:
			if req.Model != model || req.Reasoning.Effort != effort || req.Tier != "priority" {
				t.Fatal("wrong first model selection", req)
			}
		case <-ctx.Done():
			t.Fatal("missing first request")
		}
		id := nativeID(info.ID)
		var live struct {
			Thread thread
			nativePermissions
		}
		if e := peer.call(ctx, "thread/resume", object{"threadId": id, "excludeTurns": true}, &live); e != nil || live.Thread.ID != id || live.Thread.Status.Type != "active" || live.key().mode != mode || (i < 2 && !live.key().matchesProfile(readOnlyProfile)) || (i == 2 && !live.key().matchesProfile(fullProfile)) {
			t.Fatal("live permission", mode, live.key(), live.Thread.Status, e)
		}
		action := "archive"
		if i == 1 {
			action = "delete"
		}
		query := session.Manage{SessionID: info.ID, Project: p.ID, Confirmed: true, Action: action}
		views := list().Sessions
		if len(views) != 1 || views[0].CanArchive || views[0].CanDelete || c.Manage(ctx, query) == nil {
			t.Fatal("managed active thread")
		}
		select {
		case release <- struct{}{}:
		case <-ctx.Done():
			t.Fatal("model request did not finish")
		}
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(15 * time.Millisecond) {
			views = list().Sessions
			if len(views) == 1 && views[0].CanArchive && views[0].CanDelete && views[0].Activity == session.Idle {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("missing idle options", views)
			}
		}
		h, e := c.History(ctx, session.History{SessionID: info.ID})
		if e != nil || len(h.Entries) != 2 || h.Entries[0].Text != q.Text || h.Entries[1].Text != "done" {
			t.Fatal("wrong first history", e)
		}
		invalid := query
		invalid.Project = "other"
		if c.Manage(ctx, invalid) == nil {
			t.Fatal("changed wrong project")
		}
		invalid = query
		invalid.Confirmed = false
		if c.Manage(ctx, invalid) == nil {
			t.Fatal("unconfirmed mutation")
		}
		rename := session.Manage{SessionID: info.ID, Project: p.ID, Confirmed: true, Action: "rename", Title: "新的名称 · " + mode}
		if !views[0].CanRename || c.Manage(ctx, rename) != nil {
			t.Fatal("native rename failed")
		}
		named, err := peer.managementRow(ctx, id, false)
		if err != nil || named.Name != rename.Title || len(requests) != 0 {
			t.Fatal("independent title readback failed")
		}
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- c.Manage(ctx, query) }()
		}
		a, b := <-results, <-results
		if (a == nil) == (b == nil) {
			t.Fatal("expected exactly one native action", mode, action, a, b)
		}
		if len(list().Sessions) != 0 || c.Manage(ctx, query) == nil || len(requests) != 0 {
			t.Fatal("stale/deleted thread, duplicate turn or replay")
		}
		row, e := peer.managementRow(ctx, id, true)
		if e != nil || (row.ID == id) != (action == "archive") {
			t.Fatal("wrong archive state", e)
		}
		if readable := peer.call(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, nil) == nil; readable != (action == "archive") {
			t.Fatal("wrong native read status")
		}
		t.Logf("first turn %s + %s/%s/priority, active refused, concurrent %s committed once, independent catalog and read verified", mode, model, effort, action)
	}
}

// Unsubscribing all observers can leave an idle engine in memory. Use the
// existing disposable lab's restart to exercise a truly unloaded thread.
func TestIsolatedCodexManageUnloaded(t *testing.T) {
	cli := os.Getenv("TAPIT_CODEX_MANAGE_CLI")
	if cli == "" {
		t.Skip("set TAPIT_CODEX_MANAGE_CLI to an absolute bundled CLI path")
	}
	t.Setenv("TAPIT_CODEX_APPROVAL_CLI", cli)
	l := newScopeLab(t, false, false)
	p := l.c.cfg.Projects[0]
	info, e := l.c.Start(l.ctx, session.Start{Agent: "codex", Project: p.ID, Text: "isolated dormant sample"})
	if e != nil {
		t.Fatal(e)
	}
	id := nativeID(info.ID)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		h, e := l.c.History(l.ctx, session.History{SessionID: info.ID})
		if e == nil && len(h.Entries) == 2 && h.Entries[1].Text == "done" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("missing synthetic history")
		}
	}
	l.restart()
	row, e := l.c.managementRow(l.ctx, id, false)
	if e != nil || row.Status.Type != "notLoaded" || !l.c.manageable(p, row) {
		t.Fatal("not unloaded", row.Status, e)
	}
	if e := l.c.Manage(l.ctx, session.Manage{SessionID: info.ID, Project: p.ID, Action: "archive", Confirmed: true}); e != nil {
		t.Fatal("unloaded archive", e)
	}
	t.Log("archived an unloaded thread after isolated App Server restart")
}
