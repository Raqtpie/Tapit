package daemon

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/permission"
	"tapit/protocol/session"
)

type planRuntime struct {
	agents.Runtime
	caps  []string
	reads []permission.Read
	sets  []permission.Set
	next  permission.Snapshot
	err   error
}

func (a *planRuntime) Capabilities() []string { return a.caps }
func (a *planRuntime) Close() error           { return nil }
func (a *planRuntime) Permissions(_ context.Context, q permission.Read) (permission.Snapshot, error) {
	a.reads = append(a.reads, q)
	return a.next, a.err
}
func (a *planRuntime) SetPermissions(_ context.Context, q permission.Set) (permission.Snapshot, error) {
	a.sets = append(a.sets, q)
	return a.next, a.err
}

func planHost() *planRuntime {
	return &planRuntime{
		caps: []string{"permission.read", "permission.set", "permission.plan-exit"},
		next: permission.Snapshot{SessionID: "local_test", Mode: "plan", Revision: "rev1", PlanExit: "request", Choices: []string{}},
	}
}

func TestCCPlanExitUsesLinkIdentityAndClaimsEachAction(t *testing.T) {
	host := planHost()
	registry := agents.Registry{prepareAdapter{name: "cc", runtime: host}}
	if !slices.Contains(snapshot(t.Context(), registry).Agents[0].Capabilities, "permission.plan-exit") {
		t.Fatal("missing exit capability")
	}
	db := &stopStore{seen: map[string]bool{}}
	call := func(phone, id string, body protocol.Payload) protocol.Payload {
		t.Helper()
		f := negotiatedRequest(t, id, "cc", body, host.caps...)
		return deviceReply(t.Context(), db, repo.Link{DeviceID: phone}, f, registry)
	}
	r := protocol.PermissionRead{SessionID: "local_test"}
	if got := call("phone-a", "read", r).(permission.Snapshot); got.PlanExit != "request" || host.reads[0].Reader != "phone-a" || len(db.seen) != 0 {
		t.Fatal("read did not bind the phone or claimed a command")
	}
	q := protocol.PermissionSet{SessionID: r.SessionID, Mode: "plan", PlanExit: "request", Revision: "rev1"}
	host.next.PlanExit, host.next.Revision = "waiting", "rev2"
	if got := call("phone-a", "request", q).(permission.Snapshot); got.PlanExit != "waiting" || host.sets[0].Reader != "phone-a" {
		t.Fatal("request was not bound to this phone")
	}
	if got := call("phone-a", "request", q).(session.Result); got.Code != "duplicate_or_revoked" || len(host.sets) != 1 {
		t.Fatal("replayed an exit request")
	}
	host.next.PlanExit, host.next.Revision = "confirm", "rev3"
	q.PlanExit, q.Revision = "confirm", call("phone-a", "poll", r).(permission.Snapshot).Revision
	// Claude enforces challenge ownership. The daemon must pass the second
	// phone's own link identity, even if the revision is copied verbatim.
	host.err = context.Canceled
	if got := call("phone-b", "other", q).(session.Result); got.Code != "permission_unconfirmed" || host.sets[1].Reader != "phone-b" {
		t.Fatal("wrong confirmation identity or ignored denial")
	}
	host.err = nil
	host.next.Mode, host.next.PlanExit, host.next.Revision = "default", "", "rev4"
	if got := call("phone-a", "confirm", q).(permission.Snapshot); got.Mode != "default" || got.PlanExit != "" || len(host.sets) != 3 {
		t.Fatal("did not relay the verified Desktop mode")
	}
	expected := permission.Set{SessionID: q.SessionID, Mode: q.Mode, PlanExit: q.PlanExit, Revision: q.Revision, Reader: "phone-a", IncludePlanExit: true}
	if host.sets[2] != expected || len(db.seen) != 3 {
		t.Fatal("lost confirmation revision or passed through an unclaimed command")
	}
	db.revoked = true
	q.PlanExit = "cancel"
	if got := call("phone-a", "cancel", q).(session.Result); got.Code != "duplicate_or_revoked" || len(host.sets) != 3 {
		t.Fatal("forwarded a revoked cancellation")
	}
}

func TestCCPlanExitRequiresNegotiation(t *testing.T) {
	for _, scenario := range []string{"reader-opt-out", "host-opt-out", "no-device", "agy", "codex"} {
		t.Run(scenario, func(t *testing.T) {
			h := planHost()
			agent, link := "cc", repo.Link{DeviceID: "device"}
			switch scenario {
			case "host-opt-out":
				h.caps = h.caps[:2]
			case "no-device":
				link.DeviceID = ""
			case "agy", "codex":
				agent = scenario
			}
			reg := agents.Registry{prepareAdapter{name: agent, runtime: h}}
			db := &stopStore{seen: map[string]bool{}}
			call := func(id string, body protocol.Payload) protocol.Payload {
				return deviceReply(t.Context(), db, link, hostRequest{Agent: agent, ID: id, Body: body}, reg)
			}
			read := permission.Read{SessionID: h.next.SessionID, IncludePlanExit: scenario != "reader-opt-out", Reader: "forged"}
			out := call("read", &read).(permission.Snapshot)
			b, err := (protocol.Frame{ID: "response", ReplyTo: "read", Body: out}).Encode()
			if err != nil || bytes.Contains(b, []byte("plan_exit")) || h.reads[0].Reader != "" || h.reads[0].IncludePlanExit {
				t.Fatalf("unexpected state on unnegotiated read: %s", b)
			}
			q := permission.Set{SessionID: read.SessionID, IncludePlanExit: read.IncludePlanExit, PlanExit: "confirm", Mode: "plan", Revision: "r", Reader: "forged"}
			if got := call("blocked", &q).(session.Result); got.Code != "not_available" || len(db.seen) > 0 || len(h.sets) > 0 {
				t.Fatal("unnegotiated action reached host")
			}
			q.IncludePlanExit, q.PlanExit = false, ""
			if got := call("ordinary", &q).(permission.Snapshot); got.PlanExit != "" || h.sets[0].Reader != "" || h.next.PlanExit == "" {
				t.Fatal("ordinary set exposed or destroyed a device-specific state")
			}
		})
	}
}

func TestCCPlanExitOnlyConfirmAllowsDesktopModeChange(t *testing.T) {
	h := planHost()
	reg := agents.Registry{prepareAdapter{name: "cc", runtime: h}}
	q := permission.Set{SessionID: h.next.SessionID, Mode: "plan", IncludePlanExit: true, Revision: "r"}
	call := func(action string) protocol.Payload {
		q.PlanExit = action
		return deviceReply(t.Context(), &stopStore{seen: map[string]bool{}}, repo.Link{DeviceID: "phone"}, hostRequest{ID: "step", Agent: "cc", Body: &q}, reg)
	}
	for _, action := range []string{"", "cancel"} {
		if got := call(action).(permission.Snapshot); got.PlanExit != "request" || got.Mode != "plan" {
			t.Fatal("lost Plan state", action)
		}
	}
	h.next.PlanExit, h.next.Mode = "", "auto"
	for _, action := range []string{"", "request", "cancel"} {
		if got := call(action).(session.Result); got.Code != "permission_unconfirmed" {
			t.Fatal("unexpected mode change", action)
		}
	}
	h.next.Mode = "full-access"
	if got := call("confirm").(session.Result); got.Code != "permission_unconfirmed" {
		t.Fatal("accepted non-Claude mode")
	}
	h.next.Mode, h.next.SessionID = "auto", "local_other"
	if got := call("confirm").(session.Result); got.Code != "permission_unconfirmed" {
		t.Fatal("accepted wrong thread")
	}
	h.err = agents.ErrDesktopConfirmation
	if got := call("request").(session.Result); got.Code != "desktop_confirmation" {
		t.Fatal("lost desktop confirmation status")
	}
}
