//go:build !windows

package cc

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"tapit/protocol/permission"
	"tapit/protocol/session"
)

func modeSample(value string, version uint64) *modeReport {
	return &modeReport{Value: value, Version: &version}
}

func TestPlanSwitchRequiresFreshOfferAndIndependentConfirmation(t *testing.T) {
	for _, state := range []string{"plan", "default", "missing", "stale", "busy"} {
		t.Run(state, func(t *testing.T) {
			_, b, v := isolatedScope(t, func(a *Adapter) { a.PermissionSwitch = true })
			if !slices.Contains(b.Capabilities(), "permission.set") {
				t.Fatal("no permission capability")
			}
			read := permission.Read{SessionID: v.ID}
			v.Mode = modeSample("default", 1)
			b.handle("/poll", v)
			if s, err := b.Permissions(t.Context(), read); err != nil || len(s.Choices) != 0 {
				t.Fatal("old Mod offered entry", s, err)
			}
			v.Mode.CanPlan = true
			b.handle("/poll", v)
			s, err := b.Permissions(t.Context(), read)
			if err != nil || !s.Valid() || !slices.Equal(s.Choices, []string{"plan"}) {
				t.Fatal("missing offer", s, err)
			}
			set := permission.Set{SessionID: v.ID, Mode: "plan", Revision: s.Revision}
			if state == "stale" {
				v.Mode = modeSample("default", 2)
				v.Mode.CanPlan = true
				b.handle("/poll", v)
				if _, err := b.SetPermissions(t.Context(), set); err == nil {
					t.Fatal("accepted stale revision")
				}
				return
			}
			if state == "busy" {
				v.Turn = &turn{TID: "busy", State: "running"}
				b.handle("/turn", v)
				if _, err := b.SetPermissions(t.Context(), set); err == nil {
					t.Fatal("accepted busy session")
				}
				return
			}
			done := make(chan bool, 1)
			go func() {
				result, err := b.SetPermissions(t.Context(), set)
				done <- err == nil && result.Mode == "plan" && len(result.Choices) == 0
			}()
			var cmd command
			for i := 0; i < 400; i++ {
				b.mu.Lock()
				cmd, _ = b.handle("/poll", v).(command)
				b.mu.Unlock()
				if cmd.Op != "" {
					break
				}
				time.Sleep(time.Millisecond)
			}
			if cmd.Op != "enterPlan" || cmd.Version != 1 {
				t.Fatal("no dispatch")
			}
			v.Key, v.OK = cmd.Key, true
			b.mu.Lock()
			b.handle("/ack", v)
			b.mu.Unlock()
			select {
			case <-done:
				t.Fatal("confirmed from ack alone")
			default:
			}
			v.Mode = modeSample(state, 2)
			if state == "missing" {
				v.Mode = nil
			}
			b.mu.Lock()
			b.handle("/poll", v)
			b.mu.Unlock()
			if success := <-done; success != (state == "plan") {
				t.Fatal("readback mismatch")
			}
			if _, err := b.SetPermissions(t.Context(), set); err == nil {
				t.Fatal("replayed ticket")
			}
		})
	}
}

func TestReadOnlyPermissionReports(t *testing.T) {
	_, b, v := isolated(t)
	if caps := b.Capabilities(); !slices.Contains(caps, "permission.read") || slices.Contains(caps, "permission.set") {
		t.Fatal("incorrect CC permission capabilities", caps)
	}
	q := permission.Read{SessionID: v.ID}
	if _, err := b.Permissions(t.Context(), q); err == nil {
		t.Fatal("old Mod implied a permission mode")
	}
	for i, mode := range []string{"default", "acceptEdits", "plan", "auto", "dontAsk", "bypassPermissions"} {
		body, err := json.Marshal(map[string]any{
			"sid": v.SID, "id": v.ID, "project": v.Project, "self": v.Self,
			"mode": map[string]any{"value": mode, "version": i},
		})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		b.ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/poll", strings.NewReader(string(body))))
		got, err := b.Permissions(t.Context(), q)
		if rec.Code != 200 || err != nil || !got.Valid() || got.SessionID != v.ID || got.Mode != mode ||
			got.Revision != strconv.Itoa(i) || got.Sandbox != "" || got.Choices == nil || len(got.Choices) != 0 {
			t.Fatal("incorrect read-only report", rec.Code, got, err)
		}
	}
	for _, invalid := range []*modeReport{
		nil, {Value: "auto"}, modeSample("full-access", 6), modeSample("unknown", 6),
		modeSample("default", 1<<53), modeSample("auto", 4), modeSample("auto", 5),
	} {
		v.Mode = invalid
		if b.handle("/poll", v) == nil {
			t.Fatal("unreadable mode prevented the normal heartbeat")
		}
		if _, err := b.Permissions(t.Context(), q); err == nil {
			t.Fatal("returned an invalid, stale or conflicting mode", invalid)
		}
		v.Mode = modeSample("bypassPermissions", 5)
		b.handle("/poll", v)
		if p, err := b.Permissions(t.Context(), q); err != nil || p.Mode != "bypassPermissions" {
			t.Fatal("fresh unchanged mode did not recover", p, err)
		}
	}
	if len(b.opening) != 0 || b.engines[v.ID].job != nil {
		t.Fatal("mode read dispatched work")
	}
}

func TestPermissionsRequireMatchingLiveEngine(t *testing.T) {
	_, b, v := isolated(t)
	v.Mode = modeSample("plan", 8)
	b.handle("/poll", v)
	read := func(id, want string) {
		t.Helper()
		p, err := b.Permissions(t.Context(), permission.Read{SessionID: id})
		if (err != nil) != (want == "") || p.Mode != want {
			t.Fatal("unexpected permission mode", p, err)
		}
	}
	other := session.Info{ID: otherID, Project: v.Project}
	b.insert(other)
	read(otherID, "")
	read("", "")
	wrong := v
	wrong.Mode = modeSample("auto", 9)
	wrong.SID = "second-engine"
	if b.handle("/poll", wrong) != nil {
		t.Fatal("engine takeover")
	}
	wrong.SID, wrong.Self = v.SID, &other
	if b.handle("/poll", wrong) != nil {
		t.Fatal("mismatched Desktop identity")
	}
	read(v.ID, "plan")
	b.handle("/poll", event{ID: otherID, Project: other.Project, Self: &other, SID: "other", Mode: modeSample("auto", 0)})
	read(otherID, "auto")
	read(v.ID, "plan")
	e := b.engines[v.ID]
	e.seen = time.Now().Add(-modeTTL - time.Second)
	read(v.ID, "")
	v.Mode = modeSample("default", 1)
	b.handle("/poll", v)
	read(v.ID, "")
	v.Mode = modeSample("plan", 8)
	b.handle("/poll", v)
	read(v.ID, "plan")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := b.Permissions(ctx, permission.Read{SessionID: v.ID}); err == nil {
		t.Fatal("ignored cancellation")
	}
	e.seen = time.Now().Add(-time.Minute)
	read(v.ID, "")
	v.Mode = modeSample("auto", 0)
	b.handle("/poll", v)
	read(v.ID, "auto")
	e.seen = time.Now().Add(-time.Minute)
	v.SID, v.Mode = "replacement", nil
	b.handle("/poll", v)
	read(v.ID, "")
	v.Mode = modeSample("default", 1)
	b.handle("/poll", v)
	read(v.ID, "default")
	b.shutdown()
	read(v.ID, "")
}
