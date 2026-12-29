package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Exercise the same JSON bridge, pairing and capability negotiation as the APK.
func TestSessionToolsLabRoundTrip(t *testing.T) {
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
	go func() { _, err := offer.Run(ctx, host, db); done <- err }()
	phone, err := dispatch(command{Op: "pair", Invitation: offer.URI(), Name: "tools-lab"})
	if err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	go func() { daemon.Manage(ctx, db, host, relay.Client{}, sessionToolsLab()); done <- nil }()
	defer func() { cancel(); <-done }()
	opened, err := dispatch(command{Op: "open", Record: phone["record"].(string)})
	if err != nil {
		t.Fatal(err)
	}
	handle := opened["handle"].(string)
	defer drop(handle)
	snap := opened["snapshot"].(*device.Snapshot)
	if len(snap.Agents) != 3 {
		t.Fatal("missing lab hosts")
	}
	for _, host := range snap.Agents {
		t.Run(host.Name, func(t *testing.T) {
			call := func(q protocol.Payload) protocol.Payload {
				t.Helper()
				raw, e := json.Marshal(q)
				if e != nil {
					t.Fatal(e)
				}
				name := host.Name
				switch q.(type) {
				case protocol.SessionList, session.Start:
					name = ""
				}
				resp, e := dispatch(command{Op: "request", Agent: name, Handle: handle, Kind: q.Kind(), Body: raw})
				if e != nil {
					t.Fatal(q.Kind(), e)
				}
				return resp["body"].(protocol.Payload)
			}
			s := call(protocol.SessionList{Agent: host.Name}).(*session.Snapshot)
			if len(s.Sessions) != 1 || s.Sessions[0].Activity != session.Idle {
				t.Fatal("expected one idle root", s.Sessions)
			}
			root := s.Sessions[0]
			read := protocol.SessionRead{SessionID: root.ID, Step: -1}
			turn := call(read).(*message.Delta)
			if turn.TurnID == "" || !turn.Final || turn.State != "completed" {
				t.Fatal("missing completed turn")
			}
			if (turn.PromptSuggestion != "") != (host.Name == "codex" || host.Name == "cc") {
				t.Fatal("unexpected native composer hint")
			}
			panel := call(session.PanelRead{SessionID: root.ID, Project: root.Project}).(*session.Panel)
			count := map[string]int{}
			for _, row := range panel.Items {
				count[row.Kind]++
				if !row.CanOpen {
					continue
				}
				if row.SessionID == row.ID || row.Project != root.Project {
					t.Fatal("bad target", row)
				}
				hist := protocol.SessionHistory{SessionID: row.SessionID, Limit: 20}
				if p := call(hist).(*session.Page); len(p.Entries) != 2 {
					t.Fatal("missing related transcript")
				}
				got := call(message.Send{SessionID: row.SessionID, Text: "fixture message"}).(*session.Result)
				if got.Accepted != row.CanSend || row.Kind == "agent" && got.Accepted {
					t.Fatal("invalid chat access", row)
				}
				if p := call(hist).(*session.Page); got.Accepted && (len(p.Entries) != 4 || p.Entries[2].Text != "fixture message") || !got.Accepted && len(p.Entries) != 2 {
					t.Fatal("incorrect destination", row)
				}
			}
			switch host.Name {
			case "codex":
				if count["pr"] < 3 || count["worktree"] < 3 || count["side"] <= 6 || count["child"] == 0 || count["agent"] == 0 {
					t.Fatal("missing Codex sections", count)
				}
				side := call(session.CommandsRead{SessionID: root.ID, Project: root.Project, IncludeSideChat: true}).(*session.Commands)
				btw := side.Items[len(side.Items)-1]
				if btw.Name != "btw" {
					t.Fatal("missing side chat command")
				}
				res := call(session.RunCommand{SessionID: root.ID, Project: root.Project, ID: btw.ID, Args: "side question", SideChat: true, Confirmed: true}).(*session.CommandResult)
				if res.SideSessionID == "" || res.Started || call(read).(*message.Delta).TurnID != turn.TurnID {
					t.Fatal("unexpected side receipt or changed parent")
				}
			case "cc":
				if count["child"] < 2 || count["side"] != 1 {
					t.Fatal("missing child conversations")
				}
			case "agy":
				if count["fork"] == 0 || count["side"] == 0 {
					t.Fatal("missing forks or questions")
				}
			}
			if call(read).(*message.Delta).TurnID != turn.TurnID {
				t.Fatal("related input changed root")
			}
			menu := call(session.CommandsRead{SessionID: root.ID, Project: root.Project}).(*session.Commands)
			if len(menu.Items) < 2 {
				t.Fatal("missing commands")
			}
			q := session.RunCommand{SessionID: root.ID, Project: root.Project, ID: menu.Items[0].ID, Confirmed: true}
			result := call(q).(*session.CommandResult)
			if host.Name == "cc" {
				if result.Started || result.Text == "" {
					t.Fatal("missing immediate context result")
				}
			} else if !result.Started || call(read).(*message.Delta).TurnID == turn.TurnID {
				t.Fatal("command did not start a turn")
			}
			ws := call(session.WorkspaceRead{Agent: host.Name, Project: root.Project}).(*session.Workspace)
			if ws.Current != "main" || len(ws.Branches) < 2 {
				t.Fatal("missing branch choices")
			}
			branch := ws.Branches[1]
			start := session.Start{Agent: host.Name, Project: root.Project, Text: "worktree", Worktree: &session.Worktree{Base: branch.Name, Revision: ws.Branches[0].Revision}}
			if got := call(start).(*session.Result); got.Accepted || got.Code != "start_not_dispatched" {
				t.Fatal("accepted stale base")
			}
			start.Worktree.Revision = branch.Revision
			created := call(start).(*session.Snapshot).Sessions[0]
			trees := call(session.PanelRead{SessionID: created.ID, Project: created.Project}).(*session.Panel)
			if len(trees.Items) != 1 || trees.Items[0].Kind != "worktree" || trees.Items[0].Branch != branch.Name {
				t.Fatal("wrong checkout")
			}
		})
	}
}
