//go:build !windows

package cc

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

func TestDesktopManageConfirmedNativeOnly(t *testing.T) {
	for _, scenario := range []string{"archive", "delete", "refused", "busy", "wrong-project", "old-source", "missing-arm", "no-readback", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := isolated(t)
			other := session.Info{ID: otherID, Project: v.Project, CanArchive: true, CanDelete: true}
			v.Rows = []session.Info{*v.Self, other}
			b.dispatch("/index", v)
			list := func(want bool) {
				t.Helper()
				out, err := b.List(t.Context(), session.List{Agent: "cc"})
				if err != nil || len(out.Sessions) != 2 || out.Sessions[0].CanArchive || out.Sessions[1].CanArchive != want ||
					out.Sessions[1].CanDelete != want || slices.Contains(b.Capabilities(), "session.delete") != want || slices.Contains(b.Capabilities(), "session.archive") != want {
					t.Fatalf("unexpected offer %+v %v", out, err)
				}
			}
			list(false)
			v.Management = &managementReport{Offers: []managementOffer{{ID: otherID, Project: v.Project, Delete: true}}}
			b.dispatch("/poll", v)
			list(false)
			// Listing relationships alone must never authorize deletion.
			v.SideCatalog, v.ChildCatalog = true, true
			v.Management.Offers[0].ConfirmedDelete = true
			b.dispatch("/poll", v)
			list(false)
			v.SideCatalog, v.ChildCatalog = false, false
			v.Management = &managementReport{Offers: []managementOffer{{ID: otherID, Project: v.Project, Archive: true, Delete: true, ConfirmedDelete: true, DeleteReadback: true}}}
			b.dispatch("/poll", v)
			list(true)
			q := session.Manage{SessionID: otherID, Project: v.Project, Action: "archive", Confirmed: true}
			if scenario == "delete" {
				q.Action = "delete"
			}
			for _, bad := range []session.Manage{
				{SessionID: q.SessionID, Project: q.Project, Action: q.Action},
				{SessionID: v.ID, Project: q.Project, Action: q.Action, Confirmed: true},
				{SessionID: q.SessionID, Project: "other", Action: q.Action, Confirmed: true},
				{SessionID: q.SessionID, Project: q.Project, Action: "remove", Confirmed: true},
				{SessionID: "cli_fake", Project: q.Project, Action: q.Action, Confirmed: true},
			} {
				if b.Manage(t.Context(), bad) == nil {
					t.Fatal("accepted invalid target")
				}
			}
			if scenario == "old-source" {
				b.engines[v.ID].seen = time.Now().Add(-engineTTL)
				list(false)
				if b.Manage(t.Context(), q) == nil {
					t.Fatal("used retired source")
				}
				return
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- b.Manage(ctx, q) }()
			job := takeCommand(t, b, v)
			if job.Op != "manage" || job.ID != v.ID || job.SID != v.SID || job.Management == nil || *job.Management != q {
				t.Fatal("wrong native operation")
			}
			if b.Manage(t.Context(), q) == nil {
				t.Fatal("parallel mutation")
			}
			if _, ok := b.dispatch("/poll", v).(command); ok {
				t.Fatal("replayed command")
			}
			v.Managed = &managementReceipt{ID: q.SessionID, Project: q.Project, Action: q.Action}
			v.Key = job.Key
			if scenario == "busy" {
				otherEvent := event{Self: &other, ID: other.ID, Project: v.Project, SID: "target", Turn: &turn{TID: "active", State: "running"}}
				b.dispatch("/poll", otherEvent)
			}
			if scenario == "wrong-project" {
				v.Managed.Project = "other"
			}
			if scenario == "cancelled" {
				cancel()
				if <-done == nil || b.dispatch("/manage/arm", v) != nil {
					t.Fatal("late arm")
				}
				return
			}
			v.Call = "toolu_plugin_agent_test"
			if b.dispatch("/manage/confirm", v) != nil {
				t.Fatal("confirmed without arm")
			}
			if scenario != "missing-arm" {
				armed := b.dispatch("/manage/arm", v) != nil
				if armed != (scenario != "wrong-project" && scenario != "busy") || b.dispatch("/manage/arm", v) != nil {
					t.Fatal("incorrect arm")
				}
			}
			wrong := v
			wrong.Key = "wrong"
			if b.dispatch("/manage/confirm", wrong) != nil || (b.dispatch("/manage/confirm", v) != nil) != (scenario == "delete") || b.dispatch("/manage/confirm", v) != nil {
				t.Fatal("unexpected delete decision")
			}
			v.OK = scenario != "refused"
			if scenario == "no-readback" {
				v.Managed = nil
			}
			b.dispatch("/ack", v)
			success := scenario == "archive" || scenario == "delete"
			if err := <-done; (err == nil) != success {
				t.Fatal("invalid receipt", err)
			}
			if b.dispatch("/ack", v) != nil {
				t.Fatal("replayed ack")
			}
			// A stale pre-mutation index may still be in flight.
			b.dispatch("/index", v)
			if _, ok := b.index[otherID]; ok == success {
				t.Fatal("wrong catalog state")
			}
		})
	}
}

func TestDesktopDeleteOutlivesCaller(t *testing.T) {
	for _, scenario := range []string{"confirmed", "refused", "expired", "unarmed", "retired"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := isolated(t)
			v.Rows = []session.Info{*v.Self, {ID: otherID, Project: v.Project, DeletePending: &session.DeletePending{Source: "untrusted"}}}
			b.dispatch("/index", v)
			v.Management = &managementReport{Offers: []managementOffer{{ID: otherID, Project: v.Project, Delete: true, ConfirmedDelete: true, DeleteReadback: true}}}
			b.dispatch("/poll", v)
			row := func(include bool) session.Info {
				t.Helper()
				page, err := b.List(t.Context(), session.List{Agent: "cc", IncludeDeletePending: include})
				if err != nil || !page.Valid() || len(page.Sessions) != 2 {
					t.Fatalf("invalid catalog %+v: %v", page, err)
				}
				return page.Sessions[1]
			}
			if r := row(true); !r.CanDelete || r.DeletePending != nil {
				t.Fatal("trusted a catalog hint from the host")
			}
			q := session.Manage{SessionID: otherID, Project: v.Project, Action: "delete", Confirmed: true}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- b.Manage(ctx, q) }()
			job := takeCommand(t, b, v)
			v.Key, v.Call = job.Key, "toolu_pending_delete"
			v.Managed = &managementReceipt{ID: otherID, Project: v.Project, Action: "delete"}
			if scenario != "unarmed" && b.dispatch("/manage/arm", v) == nil {
				t.Fatal("did not arm")
			}
			cancel()
			err := <-done
			if scenario == "unarmed" {
				if !errors.Is(err, context.Canceled) || row(true).DeletePending != nil {
					t.Fatal("unarmed command left a pending deletion", err)
				}
				return
			}
			if !errors.Is(err, agents.ErrDeletePending) || b.dispatch("/manage/confirm", v) != nil || b.dispatch("/manage/arm", v) != nil {
				t.Fatal("the detached receipt authorized another operation", err)
			}
			if r := row(true); r.CanDelete || r.DeletePending == nil || r.DeletePending.Source != v.ID || row(false).DeletePending != nil {
				t.Fatalf("incorrect desktop routing hint %+v", r)
			}
			if b.Manage(t.Context(), q) == nil || b.engines[v.ID].job != nil {
				t.Fatal("duplicate delete or retained dispatch slot")
			}
			v.OK = true
			for _, wrong := range []string{"key", "sid", "target"} {
				bad := v
				switch wrong {
				case "key":
					bad.Key = "other"
				case "sid":
					bad.SID = "other"
				case "target":
					bad.Managed = &managementReceipt{ID: v.ID, Project: v.Project, Action: q.Action}
				}
				if b.dispatch("/ack", bad) != nil || row(true).DeletePending == nil {
					t.Fatal("mismatched receipt released pending deletion", wrong)
				}
			}
			switch scenario {
			case "retired":
				delete(b.engines, v.ID)
			case "expired":
				expired := b.pendingDeletes[otherID]
				expired.until = time.Now().Add(-time.Second)
				b.pendingDeletes[otherID] = expired
				if !row(true).CanDelete || b.dispatch("/ack", v) != nil {
					t.Fatal("expired hold did not return control to the user")
				}
				return
			case "refused":
				v.OK, v.Managed = false, nil
			}
			if b.dispatch("/ack", v) == nil || b.dispatch("/ack", v) != nil || len(b.pendingDeletes) != 0 {
				t.Fatal("late ACK did not settle exactly once")
			}
			if _, stillListed := b.index[otherID]; stillListed == (scenario == "confirmed") {
				t.Fatal("removed a row without a matching live readback")
			}
		})
	}
}

func TestDesktopStartPermissionBoundToChild(t *testing.T) {
	for _, scenario := range []string{"permission-only", "combined", "changed", "unavailable", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v := isolatedScope(t, func(a *Adapter) { a.UserPlugin = true; a.DesktopModes = scenario != "disabled" })
			version := uint64(5)
			v.Mode = &modeReport{Value: "default", Version: &version}
			v.Models = []session.Model{{ID: pinned, Efforts: []string{"low", "high"}}}
			v.ModelState = &modelReport{Model: pinned, Effort: "high", FirstGate: true, StartPermissions: []string{"acceptEdits", "bad", "acceptEdits"}}
			v.StartModels = v.Models
			if scenario == "unavailable" {
				v.ModelState.FirstGate = false
			}
			b.dispatch("/poll", v)
			page, err := b.List(t.Context(), session.List{Agent: "cc", IncludeStartModels: true})
			q := session.Start{Agent: "cc", Project: v.Project, Permission: "acceptEdits", Text: "first body"}
			available := scenario != "disabled" && scenario != "unavailable"
			if err != nil || slices.Contains(b.Capabilities(), "permission.start") != available || slices.Equal(page.Projects[0].StartPermissions, []string{"acceptEdits"}) != available {
				t.Fatal("incorrect native capabilities", page, err)
			}
			if !available {
				if _, err := b.Start(t.Context(), q); err == nil {
					t.Fatal("ungated start")
				}
				return
			}
			bad := q
			bad.Permission = "auto"
			if _, err := b.Start(t.Context(), bad); err == nil {
				t.Fatal("unoffered permission")
			}
			if scenario == "combined" {
				q.Model = pinned
				q.Effort = "low"
			}
			done := make(chan error, 1)
			go func() { _, e := b.Start(t.Context(), q); done <- e }()
			job := takeCommand(t, b, v)
			if !job.FirstGate || job.Text != "" || job.Mode != q.Permission {
				t.Fatal("unprotected start")
			}
			v.Key, v.OK, v.Created = job.Key, true, &session.Info{ID: otherID, Project: q.Project}
			if b.dispatch("/ack", v) == nil {
				t.Fatal("no child")
			}
			if b.dispatch("/first/claim", v) != nil {
				t.Fatal("parent claimed first message")
			}
			child := event{ID: otherID, Project: q.Project, SID: "child", Key: job.Key, ModelState: &modelReport{Model: pinned, Effort: "low"}}
			pick, ok := b.dispatch("/first/claim", child).(map[string]string)
			if !ok || pick["permission"] != q.Permission || pick["model"] != q.Model {
				t.Fatal("incorrect handoff")
			}
			if b.dispatch("/first/release", child) != nil {
				t.Fatal("released without permission")
			}
			child.Mode = &modeReport{Value: "default", Version: &version}
			if b.dispatch("/first/release", child) != nil {
				t.Fatal("released wrong permission")
			}
			child.Mode.Value = q.Permission
			if b.dispatch("/first/release", child) == nil {
				t.Fatal("did not release")
			}
			child.Turn = &turn{TID: "one", State: "running"}
			child.TID = "one"
			b.dispatch("/turn", child)
			if scenario == "changed" {
				version++
			}
			if (b.dispatch("/first/step", child) != nil) != (scenario != "changed") {
				t.Fatal("wrong first step")
			}
			if scenario == "changed" {
				b.dispatch("/first/cancel", child)
			}
			if err := <-done; (err == nil) != (scenario != "changed") {
				t.Fatal(err)
			}
			if b.engines[v.ID].mode.value != "default" {
				t.Fatal("parent permissions changed")
			}
		})
	}
}

func TestDesktopCanRenameItsOwnIdleSessionOnly(t *testing.T) {
	_, b, v := isolated(t)
	v.Rows = []session.Info{*v.Self}
	b.dispatch("/index", v)
	v.Management = &managementReport{Offers: []managementOffer{{ID: v.ID, Project: v.Project, Rename: true, Delete: true, ConfirmedDelete: true, DeleteReadback: true, Archive: true}}}
	b.dispatch("/poll", v)
	archive, del, rename := b.managementChoices(v.ID, v.Project)
	if archive || del || !rename {
		t.Fatal("own engine can only rename")
	}
	q := session.Manage{SessionID: v.ID, Project: v.Project, Action: "rename", Confirmed: true, Title: "Local rename"}
	ch := make(chan error, 1)
	go func() { ch <- b.Manage(t.Context(), q) }()
	j := takeCommand(t, b, v)
	if j.Op != "manage" || j.Management == nil || *j.Management != q {
		t.Fatal("bad command")
	}
	v.Key = j.Key
	v.Managed = &managementReceipt{ID: v.ID, Project: v.Project, Action: "rename", Title: "another title"}
	if b.dispatch("/manage/arm", v) != nil {
		t.Fatal("wrong title armed")
	}
	v.Managed.Title = q.Title
	if b.dispatch("/manage/arm", v) == nil {
		t.Fatal("not armed")
	}
	v.OK = true
	b.dispatch("/ack", v)
	if err := <-ch; err != nil || b.live(v.ID) == nil || b.index[v.ID].ID != v.ID || (!b.cfg.Redact && b.index[v.ID].Title != q.Title) {
		t.Fatal("rename retired the room or lost its confirmed title", err)
	}
}
