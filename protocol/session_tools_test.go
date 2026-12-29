package protocol

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"tapit/protocol/device"
	"tapit/protocol/session"
)

func TestSessionToolsNegotiatePerAgent(t *testing.T) {
	tools := []string{"session.panel", "session.commands", "session.worktree"}
	full := append(slices.Clone(tools), "agent.route", "session.start")
	host := device.Snapshot{Agents: []device.Agent{
		{Name: "codex", Available: true, Capabilities: full},
		{Name: "cc", Available: true, Capabilities: []string{"agent.route", "session.panel", "session.worktree"}},
		{Name: "agy", Available: true, Capabilities: tools},
		{Name: "offline", Capabilities: full},
	}}
	for _, phone := range []Offer{ClientOffer(), HostOffer([]string{"agent.route", "session.start"})} {
		s, ok := HostSnapshot(host, phone)
		if !ok {
			t.Fatal("invalid negotiation")
		}
		reply, ok := ClientReply(device.Hello{DeviceID: "phone"}, roundTrip(t, s), phone)
		if !ok {
			t.Fatal("invalid client snapshot")
		}
		for i, a := range reply.(*device.Snapshot).Agents {
			for _, feature := range tools {
				want := phone.Has("controls", feature) && (a.Name == "codex" || a.Name == "cc" && feature == "session.panel")
				if s.Agents[i].Offer.Has("controls", feature) != want || slices.Contains(a.Capabilities, feature) != want ||
					s.Offer.Has("controls", feature) {
					t.Fatalf("incorrect %s negotiation for %s", feature, a.Name)
				}
			}
		}
	}
}

func TestSessionToolFramesAndBindings(t *testing.T) {
	rev := strings.Repeat("a", 40)
	for _, tc := range []struct {
		feature string
		q, r    Payload
	}{
		{"session.panel", session.PanelRead{SessionID: "s", Project: "p"},
			session.Panel{SessionID: "s", Project: "p", Items: []session.PanelItem{{Kind: "goal", ID: "1", Title: "目标"}}}},
		{"session.commands", session.CommandsRead{SessionID: "s", Project: "p"},
			session.Commands{SessionID: "s", Project: "p", Items: []session.Command{{ID: "cmd", Name: "compact", Source: "builtin", Args: true}}}},
		{"session.commands", session.RunCommand{SessionID: "s", Project: "p", ID: "cmd", Args: "focus", Confirmed: true},
			session.CommandResult{SessionID: "s", Project: "p", ID: "cmd", Started: true}},
		{"session.worktree", session.WorkspaceRead{Agent: "cc", Project: "p"},
			session.Workspace{Agent: "cc", Project: "p", Current: "main", Branches: []session.Branch{{Name: "main", Revision: rev}}}},
		{"session.worktree", session.Start{Agent: "cc", Project: "p", Text: "go", Worktree: &session.Worktree{Base: "main", Revision: rev}},
			session.Snapshot{Agent: "cc", Sessions: []session.Info{{ID: "new", Project: "p"}}}},
	} {
		t.Run(tc.q.Kind(), func(t *testing.T) {
			caps := []string{"agent.route", tc.feature}
			if tc.feature == "session.worktree" {
				caps = append(caps, "session.start")
			}
			o := Negotiate(ClientOffer(), HostOffer(caps)).ForAgent("cc")
			agent := "cc"
			if _, start := tc.q.(session.Start); start {
				agent = ""
			} else {
				if !o.SupportsExtension(tc.q) || !o.SupportsExtension(tc.r) {
					t.Fatal("missing required extension")
				}
				if _, err := (Frame{ID: "q", Body: tc.q}).Encode(); err == nil {
					t.Fatal("request without an agent")
				}
				if _, err := (Frame{ID: "r", Body: tc.r}).Encode(); err == nil {
					t.Fatal("reply without a request")
				}
			}
			if _, err := (Frame{ID: "r", ReplyTo: "q", Body: tc.q}).Encode(); err == nil {
				t.Fatal("request accepted as a reply")
			}
			if _, ok := HostRequest(tc.r, o); ok {
				t.Fatal("reply dispatched as a command")
			}
			q, ok := HostRequest(roundTripAgent(t, agent, tc.q), o)
			if !ok || !reflect.DeepEqual(q, pointer(tc.q)) {
				t.Fatal("request changed in translation")
			}
			r, ok := HostReply(q, tc.r, o)
			if !ok {
				t.Fatal("reply missing")
			}
			raw, err := (Frame{ID: "r", ReplyTo: "q", Body: r}).Encode()
			if err != nil {
				t.Fatal(err)
			}
			frame, err := Decode(raw)
			if err != nil || frame.ReplyTo != "q" || frame.Agent != "" {
				t.Fatal("invalid reply envelope", err)
			}
			view, ok := ClientReply(q, frame.Body, o)
			if !ok || !reflect.DeepEqual(view, pointer(tc.r)) {
				t.Fatal("reply changed in translation")
			}
			for i, missing := range caps {
				limited := HostOffer(slices.Delete(slices.Clone(caps), i, i+1))
				_, dispatched := HostRequest(q, limited)
				_, sent := HostReply(q, r, limited)
				_, shown := ClientReply(q, r, limited)
				if dispatched || sent || shown {
					t.Fatal("accepted without", missing)
				}
			}
			for _, check := range []func(Payload, Payload, Offer) (Payload, bool){HostReply, ClientReply} {
				if _, ok := check(q, session.Result{Code: "not_available"}, o); !ok {
					t.Fatal("refusal lost")
				}
				if _, ok := check(q, session.Result{Code: "submitted", Accepted: true}, o); ok {
					t.Fatal("unscoped success")
				}
			}
			// Reuse a valid reply against a request with one changed binding.
			var fields map[string]any
			data, err := json.Marshal(q)
			if err != nil || json.Unmarshal(data, &fields) != nil {
				t.Fatal("invalid request fixture")
			}
			for _, key := range []string{"project", "session_id", "agent", "id"} {
				original, exists := fields[key]
				if !exists {
					continue
				}
				fields[key] = "codex"
				altered, err := json.Marshal(fields)
				fields[key] = original
				other := payload(q.Kind())
				if err != nil || !strict(altered, other) || !other.Valid() {
					t.Fatal("invalid alternate request", key)
				}
				_, sent := HostReply(other, r, o)
				_, shown := ClientReply(other, r, o)
				if sent || shown {
					t.Fatal("accepted mismatched", key)
				}
			}
		})
	}
}

func TestSessionToolsRejectMalformedEnvelope(t *testing.T) {
	if _, err := (Frame{ID: "q", Agent: "cc", Body: session.WorkspaceRead{Agent: "codex", Project: "p"}}).Encode(); err == nil {
		t.Fatal("ambiguous agent")
	}
	for _, raw := range []string{
		`{"v":1,"id":"q","type":"session.panel.read","body":{"session_id":"s","project":"p"}}`,
		`{"v":1,"id":"q","agent":"cc","type":"session.workspace.read","body":{"agent":"agy","project":"p"}}`,
		`{"v":1,"id":"q","agent":"cc","type":"session.commands.read","body":{"session_id":"s","project":"p","wake":true}}`,
		`{"v":1,"id":"q","agent":"cc","type":"session.command","body":{"session_id":"s","project":"p","id":"cmd","confirmed":true,"command":"extra"}}`,
		`{"v":1,"id":"q","agent":"cc","type":"session.command","body":{"session_id":"s","project":"p","id":"cmd","confirmed":false}}`,
		`{"v":1,"id":"q","type":"session.start","body":{"agent":"cc","project":"p","text":"begin","worktree":null}}`,
		`{"v":1,"id":"q","type":"session.start","body":{"agent":"cc","project":"p","text":"begin","worktree":{"base":"main","revision":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","path":"elsewhere"}}}`,
	} {
		if _, err := Decode([]byte(raw)); err == nil {
			t.Fatal("accepted malformed session tool frame")
		}
	}
	legacy := session.Start{Agent: "cc", Project: "p", Text: "begin"}
	raw, err := (Frame{ID: "q", Body: legacy}).Encode()
	if err != nil || bytes.Contains(raw, []byte("worktree")) {
		t.Fatal("worktree field on plain start")
	}
	if _, ok := HostRequest(legacy, HostOffer([]string{"session.start"})); !ok {
		t.Fatal("lost legacy start")
	}
}

func TestPanelActionsNarrowedWithoutChangingSource(t *testing.T) {
	q := session.PanelRead{SessionID: "s", Project: "p"}
	target := session.PanelItem{Kind: "side", ID: "item", Title: "child", SessionID: "child", Project: "p", CanOpen: true, CanSend: true}
	reader := session.PanelItem{Kind: "agent", ID: "worker", Title: "helper", SessionID: "worker", Project: "p", CanOpen: true}
	label := session.PanelItem{Kind: "fork", ID: "past", Title: "previous"}
	panel := session.Panel{SessionID: "s", Project: "p", Items: []session.PanelItem{target, reader, label}}
	for _, check := range []func(Payload, Payload, Offer) (Payload, bool){HostReply, ClientReply} {
		for _, caps := range [][]string{nil, {"message.send"}, {"session.history"}, {"session.history", "message.send"}} {
			o := HostOffer(append(caps, "agent.route", "session.panel"))
			reply, ok := check(q, &panel, o)
			if !ok || !reply.Valid() {
				t.Fatal("lost panel")
			}
			items := reply.(*session.Panel).Items
			open := o.Has("controls", "session.history")
			want := []session.PanelItem{target, reader, label}
			if !open {
				for i := range want {
					want[i].SessionID, want[i].Project, want[i].CanOpen = "", "", false
				}
			}
			want[0].CanSend = open && o.Has("controls", "message.send")
			if !slices.Equal(items, want) || !slices.Equal(panel.Items, []session.PanelItem{target, reader, label}) {
				t.Fatal("incorrect projection", caps)
			}
		}
	}
}

func TestSideCommandRequiresNegotiationAndExactReceipt(t *testing.T) {
	caps := []string{"agent.route", "session.panel", "session.commands", "session.history", "session.start", "message.send"}
	legacy := HostOffer(caps)
	current := HostOffer(append(caps, "session.commands.side"))
	menu := session.CommandsRead{SessionID: "parent", Project: "p", IncludeSideChat: true}
	run := session.RunCommand{SessionID: "parent", Project: "p", ID: "cmd", Confirmed: true, Args: "question", SideChat: true}
	receipt := session.CommandResult{SessionID: "parent", Project: "p", ID: "cmd", SideSessionID: "child"}
	for _, v := range []Payload{menu, run, receipt} {
		if !current.ForAgent("codex").SupportsExtension(v) || legacy.SupportsExtension(v) || current.ForAgent("cc").SupportsExtension(v) {
			t.Fatal("bad side negotiation", v.Kind())
		}
	}
	if !matching(&run, &receipt, current) {
		t.Fatal("side response not recognized")
	}
	run.SideChat = false
	if matching(&run, &receipt, current) {
		t.Fatal("ordinary command accepted side link")
	}
	receipt.SideSessionID = run.SessionID
	if receipt.Valid() {
		t.Fatal("parent addressed as a side chat")
	}
}
