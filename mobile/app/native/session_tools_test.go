package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"tapit/internal/security"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/session"
)

// Exercise the mobile JSON boundary over a private TLS pipe. A stale request
// that writes to the pipe instead of refusing locally will block the test.
func TestSessionToolsMobileExchangeAndWithdrawal(t *testing.T) {
	p := openFollowPeer(t)
	handle := t.Name()
	links.Store(handle, p.phone)
	t.Cleanup(func() { drop(handle) })

	tools := []string{"session.panel", "session.commands", "session.predict", "session.worktree"}
	base := []string{"agent.route", "session.start", "session.history", "message.send"}
	full := protocol.HostOffer(append(slices.Clone(base), tools...))
	refresh := func(enabled bool) {
		t.Helper()
		o := full
		if !enabled {
			o = protocol.HostOffer(base)
		}
		wait := p.exchange("hello", "", &protocol.DeviceHello{DeviceID: "phone"}, true)
		p.write(protocol.Frame{ID: "reply", ReplyTo: "hello", Body: protocol.DeviceSnapshot{Agents: []protocol.Agent{
			{Name: "cc", Available: true, Offer: o},
			{Name: "codex", Available: true, Offer: full},
		}}})
		snapshot := p.result(wait, "hello", nil).(*device.Snapshot)
		for _, cap := range tools {
			if slices.Contains(snapshot.Agents[0].Capabilities, cap) != enabled ||
				p.phone.wire.agents["cc"].Has("controls", cap) != enabled ||
				!p.phone.wire.agents["codex"].Has("controls", cap) {
				t.Fatal("incorrect refreshed capability", cap)
			}
		}
	}
	requests := []struct {
		agent, kind, body string
		reply             protocol.Payload
	}{
		{"cc", "session.panel.read", `{"session_id":"s","project":"p"}`,
			&session.Panel{SessionID: "s", Project: "p", Items: []session.PanelItem{}}},
		{"cc", "session.commands.read", `{"session_id":"s","project":"p"}`,
			&session.Commands{SessionID: "s", Project: "p", Items: []session.Command{}}},
		{"cc", "session.command", `{"session_id":"s","project":"p","id":"cmd","args":"focus","confirmed":true}`,
			&session.CommandResult{SessionID: "s", Project: "p", ID: "cmd", Text: "done"}},
		{"cc", "session.predict", `{"session_id":"s","project":"p","turn_id":"t"}`,
			&session.Prediction{SessionID: "s", Project: "p", TurnID: "t", Text: "Show me the change"}},
		{"cc", "session.workspace.read", `{"agent":"cc","project":"p"}`,
			&session.Workspace{Agent: "cc", Project: "p", Branches: []session.Branch{}}},
		{"", "session.start", `{"agent":"cc","project":"p","text":"go","worktree":{"base":"main","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`,
			&session.Snapshot{Agent: "cc", Sessions: []session.Info{{ID: "new", Project: "p"}}}},
	}
	for _, enabled := range []bool{true, false, true} {
		refresh(enabled)
		for _, tc := range requests {
			type answer struct {
				data object
				err  error
			}
			done := make(chan answer, 1)
			go func() {
				data, err := dispatch(command{Op: "request", Handle: handle, Agent: tc.agent, Kind: tc.kind, Body: json.RawMessage(tc.body)})
				done <- answer{data, err}
			}()
			var want protocol.Payload = session.Result{Code: "not_available"}
			if enabled {
				raw, err := security.Read(p.conn)
				if err != nil {
					t.Fatal("missing request", err)
				}
				request, err := protocol.Decode(raw)
				if err != nil || request.Agent != tc.agent || request.Body.Kind() != tc.kind {
					t.Fatal("incorrect session request", tc.kind, err)
				}
				var gotBody, wantBody object
				data, err := json.Marshal(request.Body)
				if err != nil || json.Unmarshal(data, &gotBody) != nil || json.Unmarshal([]byte(tc.body), &wantBody) != nil || !reflect.DeepEqual(gotBody, wantBody) {
					t.Fatal("changed request", tc.kind)
				}
				p.write(protocol.Frame{ID: "reply", ReplyTo: request.ID, Body: tc.reply})
				want = tc.reply
			}
			select {
			case got := <-done:
				if got.err != nil || got.data["type"] != want.Kind() || !reflect.DeepEqual(got.data["body"], want) || p.phone.broken {
					t.Fatal("wrong response or dropped link", tc.kind, got.err)
				}
			case <-time.After(time.Second):
				t.Fatal("unexpected outbound request", tc.kind)
			}
		}
	}
}

func TestSessionToolStaleReplyClosesLinkWithoutRetry(t *testing.T) {
	p := openFollowPeer(t)
	p.phone.wire.agents["codex"] = protocol.HostOffer([]string{"agent.route", "session.predict"})
	q := &session.Predict{SessionID: "s", Project: "p", TurnID: "t"}
	wait := p.exchange("q", "codex", q, true)
	p.write(protocol.Frame{ID: "r", ReplyTo: "q", Body: session.Prediction{SessionID: "s", Project: "p", TurnID: "old", Text: "stale"}})
	p.result(wait, "", errFrame)
	p.result(p.exchange("next", "codex", q, false), "", errLink)
}

func TestSessionToolFailedRefreshClearsOffers(t *testing.T) {
	p := openFollowPeer(t)
	p.phone.wire.agents["cc"] = protocol.HostOffer([]string{"agent.route", "session.commands"})
	wait := p.exchange("hello", "", &protocol.DeviceHello{DeviceID: "phone"}, true)
	p.write(protocol.Frame{ID: "reply", ReplyTo: "hello", Body: session.Result{Code: "not_available"}})
	p.result(wait, "hello", nil)
	q := &session.RunCommand{SessionID: "s", Project: "p", ID: "cmd", Confirmed: true}
	p.result(p.exchange("queued", "cc", q, false), "", errNotNegotiated)
	if p.phone.broken {
		t.Fatal("refused command broke the link")
	}
}
