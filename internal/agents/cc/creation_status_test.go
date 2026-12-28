//go:build !windows

package cc

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestPrivateCreationDiagnostics(t *testing.T) {
	a, b, v := isolatedScope(t, func(a *Adapter) { a.Projects = append(a.Projects, t.TempDir()) })
	check := func(status string, live, idle int, projects ...string) {
		t.Helper()
		r := CreationStatus(t.Context(), a.Home)
		if r == nil || r.Status != status || r.Live != live || r.Idle != idle || !slices.Equal(r.Projects, projects) {
			t.Fatalf("unexpected diagnostic: %#v, expected %s %v", r, status, projects)
		}
		raw, _ := json.Marshal(r)
		for _, s := range []string{v.ID, v.SID, v.Project, a.Home, "private", "secret"} {
			if strings.Contains(string(raw), s) {
				t.Fatal("private detail returned")
			}
		}
	}
	update := func(v event) {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.handle("/poll", v) == nil {
			t.Fatal("invalid fixture heartbeat")
		}
	}
	v.CreateTargets = nil
	update(v)
	check("checked", 1, 1, "unknown", "unknown")
	if b.creationHost(v.Project) != "" {
		t.Fatal("missing explicit target list implied creation permission")
	}
	target := b.cfg.Projects[1].ID
	list := []string{target}
	v.CreateTargets = &list
	v.CreationNotes = map[string]string{v.Project: "rule_ask", target: "secret", "unregistered": "denied"}
	update(v)
	check("checked", 1, 1, "rule_ask", "ready")
	list = nil
	v.CreationNotes = map[string]string{v.Project: "ready", target: "private rule body"}
	update(v)
	check("checked", 1, 1, "unknown", "unknown")
	if b.creationHost(target) != "" || b.creationHost(v.Project) != "" {
		t.Fatal("notes granted creation")
	}
	v.CreationNotes = map[string]string{v.Project: "denied", target: "ask"}
	update(v)
	check("checked", 1, 1, "denied", "ask")
	other := v
	copySelf := *v.Self
	other.ID, copySelf.ID = otherID, otherID
	other.Self = &copySelf
	other.SID = "other"
	other.CreationNotes = map[string]string{v.Project: "restricted", target: "ask"}
	update(other)
	check("checked", 2, 2, "mixed", "ask")
	b.mu.Lock()
	for _, e := range b.engines {
		e.current = turn{State: "running", TID: "t"}
	}
	b.mu.Unlock()
	check("busy", 2, 0)
	b.mu.Lock()
	for _, e := range b.engines {
		e.seen = time.Now().Add(-2 * engineTTL)
	}
	b.mu.Unlock()
	check("no_session", 0, 0)
	a.Shutdown()
	check("unavailable", 0, 0)
	if err := os.Remove(filepath.Join(a.root(), "enabled")); err != nil {
		t.Fatal(err)
	}
	if got := CreationStatus(t.Context(), a.Home); got != nil {
		t.Fatal("diagnosis on unconfigured profile")
	}
}

func TestCreationDiagnosticsNoGrantAndNoMutation(t *testing.T) {
	a, b, _ := isolatedScope(t, func(a *Adapter) { a.NativeCreate = false })
	r := CreationStatus(t.Context(), a.Home)
	if r == nil || r.Status != "disabled" || len(r.Projects) > 0 {
		t.Fatal("expected disabled")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.opening) != 0 || b.engines[chatID].job != nil || len(b.parents) != 0 {
		t.Fatal("diagnostic performed an action")
	}
}

func TestCreationStatusCountsConcurrentCatalogsWithoutDisclosingIDs(t *testing.T) {
	a, b, v := isolatedScope(t, nil)
	other := *v.Self
	other.ID = otherID
	v.Self, v.ID, v.SID = &other, other.ID, "second"
	const alias = "mythos-magpie-1234567890[1m]"
	func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.handle("/poll", v) == nil {
			t.Fatal("could not register second engine")
		}
		b.engines[chatID].models = []session.Model{{ID: "shared"}, {ID: alias, Efforts: []string{"high"}}}
		b.engines[other.ID].models = []session.Model{{ID: "shared", Efforts: []string{"low", "high"}}, {ID: "other"}}
		b.engines[other.ID].current = turn{State: "running", TID: "t"}
		b.magpie.cache = map[string]magpieEntry{alias: {ID: "cloud/secret-route", Label: "Demo"}}
		b.magpie.watches = map[string]magpieWatch{alias: {expires: time.Now().Add(time.Minute)}}
	}()
	r := CreationStatus(t.Context(), a.Home)
	if r == nil || r.Live != 2 || r.Idle != 1 || r.NativeModels != 3 || r.Aliases != 1 ||
		r.Resolved != 1 || r.WithEffort != 2 || r.Multiple != 1 || r.EffortSessions != 1 {
		t.Fatalf("menus counted incorrectly: %+v", r)
	}
	if r.ResolvedRoutes != 1 || len(r.Menus) != 2 || r.Menus[0].IDs != 2 || r.Menus[1].IDs != 2 ||
		r.Menus[0].Aliases+r.Menus[1].Aliases != 1 || r.Menus[0].Deployments+r.Menus[1].Deployments != 3 {
		t.Fatalf("union and individual menus were confused: %+v", r)
	}
	raw, _ := json.Marshal(r)
	if strings.Contains(string(raw), alias) || strings.Contains(string(raw), "Demo") || strings.Contains(string(raw), "secret-route") {
		t.Fatal("model disclosed")
	}
}
