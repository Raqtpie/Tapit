package main

import (
	"slices"
	"testing"

	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/session"
)

func TestTasksAreOnlyBoundToClaudeDesktop(t *testing.T) {
	var wire controlWire
	task := protocol.HostOffer([]string{"agent.route", "session.task", "session.history"})
	noRoute := protocol.HostOffer([]string{"session.task", "session.history"})
	snapshot := protocol.DeviceSnapshot{Agents: []protocol.Agent{
		{Name: "cc", Available: true, Offer: task},
		{Name: "codex", Available: true, Offer: task},
	}}
	for _, enabled := range []bool{true, false} {
		if !enabled {
			snapshot.Agents[0].Offer = noRoute
		}
		reply, err := wire.reply(device.Hello{DeviceID: "phone"}, protocol.ClientOffer(), "request", protocol.Frame{ID: "reply", ReplyTo: "request", Body: &snapshot})
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range reply.Body.(*device.Snapshot).Agents {
			want := enabled && entry.Name == "cc"
			if slices.Contains(entry.Capabilities, "session.task") != want || wire.agents[entry.Name].Has("controls", "session.task") != want {
				t.Fatal("native and app offers must agree for this connection", entry.Name)
			}
		}
	}
}

func TestMobileTaskReceiptAndWithdrawal(t *testing.T) {
	peer := openFollowPeer(t)
	task := &session.Task{SessionID: "s", ID: "suggested", Action: "here"}
	peer.phone.wire.agents["cc"] = protocol.HostOffer([]string{"agent.route", "session.task"})
	wait := peer.exchange("q", "cc", task, true)
	peer.write(protocol.Frame{ID: "receipt", ReplyTo: "q", Body: session.Result{Accepted: true, Code: "submitted"}})
	if got := peer.result(wait, "q", nil).(*session.Result); !got.Accepted || got.Code != "submitted" {
		t.Fatal("wrong task receipt")
	}
	peer.phone.wire.agents["cc"] = protocol.HostOffer([]string{"agent.route", "session.history"})
	wait = peer.exchange("new", "cc", task, false)
	peer.result(wait, "", errNotNegotiated)
	if peer.phone.broken {
		t.Fatal("capability change broke link")
	}
}
