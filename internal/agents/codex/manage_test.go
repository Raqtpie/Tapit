package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

func TestManagementEligibility(t *testing.T) {
	for _, ua := range []string{"", "tapit/0.179.0", "tapit/0.180.0-alpha.5", "tapit/unknown", "tapit/1.0.0"} {
		if supportsManagement(ua) {
			t.Fatal("unknown contract", ua)
		}
	}
	for _, ua := range []string{"tapit/0.180.0-alpha.5.1 (Mac OS; arm64)", "Codex Desktop/0.180.0", "tapit/0.181.0"} {
		if !supportsManagement(ua) {
			t.Fatal("missing native contract", ua)
		}
	}
	c, s := example(t)
	p := s.project
	row := thread{ID: tid, Cwd: p.Dir, ProjectID: p.Native, Source: json.RawMessage(`"vscode"`), Status: runtimeStatus{Type: "idle"}}
	if c.manageable(p, row) || slices.Contains(c.Capabilities(), "session.delete") {
		t.Fatal("no reported server contract")
	}
	c.management = true
	if !c.manageable(p, row) || !slices.Contains(c.Capabilities(), "session.archive") || !slices.Contains(c.Capabilities(), "session.delete") {
		t.Fatal("missing actions")
	}
	for _, change := range []func(*thread){
		func(v *thread) { v.ProjectID = "" },
		func(v *thread) { v.Cwd += "/other" },
		func(v *thread) { v.Status.Type = "active" },
		func(v *thread) { v.Status.Type = "systemError" },
		func(v *thread) { v.Status.ActiveFlags = []string{"waitingOnApproval"} },
		func(v *thread) { v.Source = nil },
		func(v *thread) { v.ParentThreadID = foreign },
		func(v *thread) { v.AttachedToThreadID = foreign },
	} {
		changed := row
		change(&changed)
		if c.manageable(p, changed) {
			t.Fatal("eligible ambiguous or active row")
		}
	}
	s.pending = []*request{{}}
	if c.manageable(p, row) {
		t.Fatal("unresolved native approval")
	}
	sendEvent(c, "thread/deleted", object{"threadId": tid}, "")
	if c.states[tid] != nil {
		t.Fatal("stale native state")
	}
}

func TestFirstPermissionRefusesUnverifiedSettingsBeforePrompt(t *testing.T) {
	for name, mutate := range map[string]func(object){
		"reviewer ignored": func(v object) { v["approvalsReviewer"] = "user" },
		"profile omitted":  func(v object) { delete(v, "activePermissionProfile") },
		"custom":           func(v object) { v["activePermissionProfile"] = object{"id": "custom"} },
		"different roots":  func(v object) { v["runtimeWorkspaceRoots"] = []string{"/other"} },
		"policy changed":   func(v object) { v["approvalPolicy"] = "never" },
		"network changed":  func(v object) { v["sandbox"] = object{"type": "readOnly", "networkAccess": true} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newSessionFixture(t)
			c := f.client
			c.cfg.Create = true
			q := session.Start{Agent: "codex", Project: f.project.ID, Permission: "approve-for-me", Text: "private-first-prompt"}
			result := make(chan error, 1)
			go func() { _, e := c.Start(t.Context(), q); result <- e }()
			f.next("project/list").reply(object{"data": []object{{"id": f.project.Native, "roots": []object{{"path": f.project.Dir}}}}})
			f.next("configRequirements/read").reply(object{"requirements": nil})
			f.next("permissionProfile/list").reply(object{"data": []object{{"id": readOnlyProfile, "allowed": true}}})
			call := f.next("thread/start")
			var params object
			if json.Unmarshal(call.Params, &params) != nil || params["approvalsReviewer"] != "auto_review" || params["approvalPolicy"] != "on-request" || params["permissions"] != nil || bytes.Contains(call.Params, []byte(q.Text)) {
				t.Fatal("early prompt or sandbox override")
			}
			reply := object{"thread": f.row(tid), "cwd": f.project.Dir, "approvalsReviewer": "auto_review", "approvalPolicy": "on-request",
				"sandbox": object{"type": "readOnly", "networkAccess": false}, "activePermissionProfile": object{"id": readOnlyProfile},
				"runtimeWorkspaceRoots": []string{f.project.Dir}}
			mutate(reply)
			call.reply(reply)
			select {
			case e := <-result:
				if !errors.Is(e, agents.ErrStartNotDispatched) {
					t.Fatal(e)
				}
			case extra := <-f.calls:
				t.Fatal("unexpected RPC", extra.Method)
			}
		})
	}
}

func TestStartPermissionsRequireProfilesAndReviewer(t *testing.T) {
	for _, tc := range []struct {
		p    profileAccess
		want []string
	}{
		{profileAccess{full: true, user: true}, nil},
		{profileAccess{workspace: true, auto: true, full: true}, []string{"approve-for-me"}},
		{profileAccess{workspace: true, user: true, full: true}, []string{"on-request"}},
		{profileAccess{readOnly: true, user: true, full: true}, []string{"on-request", "full-access"}},
	} {
		if got := tc.p.startChoices(); !slices.Equal(got, tc.want) {
			t.Fatal("wrong managed choices", got)
		}
	}
}
