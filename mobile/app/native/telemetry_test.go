package main

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// No real profiles or installed agents. Exercise the JSON command boundary,
// production native wire, local relay and daemon up to a synthetic runtime.
type telemetryFixture struct {
	agents.Scaffold
	agents.Runtime
	disabled *atomic.Bool
	resetAt  int64
}

func (a telemetryFixture) Open(context.Context) (agents.Runtime, error) { return a, nil }
func (telemetryFixture) Close() error                                   { return nil }
func (a telemetryFixture) Capabilities() []string {
	if a.disabled.Load() {
		return []string{}
	}
	return []string{"session.step", "session.context", "session.changes", "message.steer"}
}
func (a telemetryFixture) Usage(context.Context) *device.Usage {
	return &device.Usage{Windows: []device.UsageWindow{{WindowMinutes: 300, Remaining: 0, ResetsAt: a.resetAt}}}
}
func (telemetryFixture) Steps(_ context.Context, q protocol.StepsRead) (protocol.SessionSteps, error) {
	return protocol.SessionSteps{SessionID: q.SessionID, TurnID: q.TurnID, Steps: []protocol.TurnStep{{
		SessionID: q.SessionID, TurnID: q.TurnID, StepID: "test-step", Sequence: 1, Type: "tool", Tool: "edit", Status: "running", Summary: "demo.go",
	}}}, nil
}
func (telemetryFixture) Context(_ context.Context, q protocol.ContextRead) (protocol.SessionContext, error) {
	if q.SessionID != "s" {
		return protocol.SessionContext{}, agents.ErrNotImplemented
	}
	n := int64(231)
	return protocol.SessionContext{SessionID: q.SessionID, UsedTokens: &n}, nil
}
func (telemetryFixture) Changes(_ context.Context, q protocol.ChangesRead) (protocol.SessionChanges, error) {
	r := protocol.SessionChanges{SessionID: q.SessionID, Scope: "workspace", Files: []protocol.ChangedFile{}}
	switch {
	case q.Scope == "branch" && q.Cursor == "":
		n := 1
		patch := "@@ -0,0 +1 @@\n+demo\n"
		r.Files = append(r.Files, protocol.ChangedFile{Path: "src/demo.go", Kind: "add", Diff: &patch, Add: &n})
		r.Next = "page2"
	case q.Scope == "workspace" && q.Cursor == "page2":
		r.Files = append(r.Files, protocol.ChangedFile{Path: "docs/demo.md", Kind: "update"})
	default:
		return protocol.SessionChanges{}, agents.ErrNotImplemented
	}
	return r, nil
}
func (telemetryFixture) Steer(_ context.Context, q message.Steer) error {
	if !reflect.DeepEqual(q, message.Steer{SessionID: "s", TurnID: "t", Text: "hint"}) {
		return agents.ErrPromptNotSubmitted
	}
	return nil
}

func TestNativeTelemetryAndSteerOverLocalRelay(t *testing.T) {
	addr, db := local(t)
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(host, addr, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, e := offer.Run(ctx, host, db); done <- e }()
	paired, err := dispatch(command{Op: "pair", Invitation: offer.URI(), Name: "test-device"})
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	adapter := telemetryFixture{
		Scaffold: agents.Scaffold{ID: "sample"}, disabled: new(atomic.Bool),
		resetAt: time.Now().Add(time.Hour).Unix(),
	}
	go func() { daemon.Manage(ctx, db, host, relay.Client{}, agents.Registry{adapter}); done <- nil }()
	defer func() { cancel(); <-done }()
	opened, err := dispatch(command{Op: "open", Record: paired["record"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened["handle"].(string)
	defer drop(handle)
	snapshot := opened["snapshot"].(*device.Snapshot)
	checkUsage := func(snapshot *device.Snapshot) {
		t.Helper()
		if len(snapshot.Agents) != 1 || snapshot.Agents[0].Name != adapter.ID {
			t.Fatal("wrong agent")
		}
		// Exercise the JSON passed to JS, including an explicit zero balance.
		var view struct{ Usage map[string][]map[string]int64 }
		want := map[string][]map[string]int64{"windows": {
			{"window_minutes": 300, "remaining": 0, "resets_at": adapter.resetAt},
		}}
		raw, err := json.Marshal(snapshot.Agents[0])
		if err != nil || json.Unmarshal(raw, &view) != nil || !reflect.DeepEqual(view.Usage, want) ||
			!slices.Contains(snapshot.Agents[0].Capabilities, "agent.usage") {
			t.Fatal("lost negotiated subscription usage in the mobile view", string(raw))
		}
	}
	checkUsage(snapshot)
	for _, cap := range adapter.Capabilities() {
		if !slices.Contains(snapshot.Agents[0].Capabilities, cap) {
			t.Fatal("missing negotiated capability", cap)
		}
	}
	requests := []struct{ kind, request, reply, body string }{
		{"session.steps.read", `{"session_id":"s","turn_id":"t"}`, "session.steps",
			`{"session_id":"s","turn_id":"t","steps":[{"session_id":"s","turn_id":"t","step_id":"test-step","sequence":1,"type":"tool","tool":"edit","summary":"demo.go","status":"running"}]}`},
		{"session.context.read", `{"session_id":"missing"}`, "session.result", `{"accepted":false,"code":"not_available"}`},
		{"session.context.read", `{"session_id":"s"}`, "session.context", `{"session_id":"s","used_tokens":231}`},
		{"session.changes.read", `{"session_id":"s","scope":"branch"}`, "session.changes",
			`{"session_id":"s","files":[{"path":"src/demo.go","kind":"add","diff":"@@ -0,0 +1 @@\n+demo\n","add":1}],"next":"page2","scope":"workspace"}`},
		{"session.changes.read", `{"session_id":"s","scope":"workspace","cursor":"page2"}`, "session.changes",
			`{"session_id":"s","files":[{"path":"docs/demo.md","kind":"update"}],"scope":"workspace"}`},
		{"message.steer", `{"session_id":"s","turn_id":"old","text":"hint"}`, "session.result", `{"accepted":false,"code":"prompt_not_submitted"}`},
		{"message.steer", `{"session_id":"s","turn_id":"t","text":"hint"}`, "session.result", `{"accepted":true,"code":"submitted"}`},
	}
	for _, tc := range requests {
		reply, err := dispatch(command{Op: "request", Handle: handle, Agent: adapter.ID, Kind: tc.kind, Body: json.RawMessage(tc.request)})
		if err != nil || reply["type"] != tc.reply {
			t.Fatal("unexpected return", tc.kind, err)
		}
		raw, err := json.Marshal(reply["body"])
		var got, want object
		if err != nil || json.Unmarshal(raw, &got) != nil || json.Unmarshal([]byte(tc.body), &want) != nil || !reflect.DeepEqual(got, want) {
			t.Fatal("changed mobile fields", tc.kind, string(raw))
		}
	}
	// An optional request may already be queued in JS at the instant a
	// refreshed hello removes its capability. It must not close the handle.
	hello, err := json.Marshal(protocol.DeviceHello{DeviceID: paired["device"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	refresh := func(disable bool) {
		t.Helper()
		adapter.disabled.Store(disable)
		reply, e := dispatch(command{Op: "request", Handle: handle, Kind: "device.hello", Body: hello})
		if e != nil || reply["type"] != "device.snapshot" {
			t.Fatal("could not refresh capabilities on existing link", e)
		}
		checkUsage(reply["body"].(*device.Snapshot))
	}
	refresh(true)
	for _, tc := range requests {
		reply, e := dispatch(command{Op: "request", Handle: handle, Agent: adapter.ID, Kind: tc.kind, Body: json.RawMessage(tc.request)})
		if e != nil || reply["type"] != "session.result" || reply["body"] != (session.Result{Code: "not_available"}) {
			t.Fatal("stale operation was not refused locally", tc.kind, e)
		}
	}
	refresh(false)
	reply, err := dispatch(command{Op: "request", Handle: handle, Agent: adapter.ID, Kind: "session.context.read", Body: json.RawMessage(`{"session_id":"s"}`)})
	if err != nil || reply["type"] != "session.context" {
		t.Fatal("link did not recover after capability refresh", err)
	}
}
