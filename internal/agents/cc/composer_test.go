//go:build !windows

package cc

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

func composerFixture(t *testing.T) (*bridge, event, *commandList) {
	t.Helper()
	_, b, v := isolated(t)
	v.CanCommands, v.CanPredict = true, true
	v.Turn = &turn{TID: "first", State: "completed"}
	b.dispatch("/poll", v)
	list := &commandList{Registration: uuid.NewString(), TID: "first", Items: []commandEntry{
		{Name: "context", Source: "builtin"}, {Name: "compact", Source: "builtin"},
		{Name: "local-test", Source: "user", Description: "Test skill"},
		{Name: "plugin:test", Source: "plugin", Plugin: "plugin"},
		{Name: "reload-plugins", Source: "builtin"}, {Name: "config", Source: "builtin"},
		{Name: "tapit-cc:effort-high", Source: "plugin", Plugin: "tapit-cc"},
		{Name: "bad:owner", Source: "plugin", Plugin: "other"},
		{Name: "mcp:test", Source: "mcp"}, {Name: "!echo", Source: "user"},
		{Name: "ambiguous", Source: "user"}, {Name: "Ambiguous", Source: "user"},
		{Name: "login", Source: "user"}, {Name: "example:exec", Source: "plugin", Plugin: "example"},
	}}
	return b, v, list
}

func composerMenuTest(t *testing.T, b *bridge, v event, list *commandList) session.Commands {
	t.Helper()
	reply := make(chan session.Commands, 1)
	go func() {
		out, _ := b.Commands(t.Context(), session.CommandsRead{SessionID: v.ID, Project: v.Project})
		reply <- out
	}()
	c := takeCommand(t, b, v)
	if c.Op != "commands" || c.Project != v.Project || c.SID != v.SID || c.TID != v.Turn.TID {
		t.Fatal("unexpected command query", c.Op)
	}
	v.Key, v.OK, v.CommandList = c.Key, true, list
	b.dispatch("/ack", v)
	menu := <-reply
	if !menu.Valid() || len(menu.Items) != 4 || menu.Items[0].Args || !menu.Items[1].Args || menu.Items[0].Name != "context" ||
		menu.Items[2].Description != "" {
		t.Fatalf("unsafe menu %+v", menu)
	}
	return menu
}

func TestCCComposerCommand(t *testing.T) {
	b, v, list := composerFixture(t)
	caps := b.Capabilities()
	if !slices.Contains(caps, "session.commands") || !slices.Contains(caps, "session.predict") {
		t.Fatal("missing capabilities", caps)
	}
	menu := composerMenuTest(t, b, v, list)
	for _, tc := range []struct {
		name  string
		row   int
		args  string
		stale func(*commandList)
	}{
		{"context", 0, "", nil},
		{"project", 2, "review it", nil},
		{"args rejected", 0, "bogus", nil},
		{"changed description", 2, "", func(l *commandList) { l.Items[2].Description = "Changed" }},
		{"changed source", 3, "", func(l *commandList) { l.Items[3].Source = "user"; l.Items[3].Plugin = "" }},
		{"registration changed", 0, "", func(l *commandList) { l.Registration = uuid.NewString() }},
		{"removed", 1, "", func(l *commandList) { l.Items = l.Items[:1] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := menu.Items[tc.row]
			q := session.RunCommand{SessionID: v.ID, Project: v.Project, ID: row.ID, Confirmed: true, Args: tc.args}
			results := make(chan session.CommandResult, 1)
			go func() {
				out, _ := b.RunCommand(t.Context(), q)
				results <- out
			}()
			c := takeCommand(t, b, v)
			if c.Op != "runCommand" || c.Text != q.Args || c.Project != v.Project || c.TID != "first" {
				t.Fatal("wrong target")
			}
			fresh := *list
			fresh.Items = slices.Clone(list.Items)
			if tc.stale != nil {
				tc.stale(&fresh)
			}
			ack := v
			ack.CommandList = &fresh
			if b.dispatch("/composer/arm", ack) != nil {
				t.Fatal("wrong key")
			}
			ack.Key = c.Key
			arm := b.dispatch("/composer/arm", ack)
			want := tc.stale == nil && (tc.args == "" || row.Args)
			if (arm != nil) != want || b.dispatch("/composer/arm", ack) != nil {
				t.Fatal("wrong arm or replay")
			}
			if want && arm.(map[string]any)["name"] != row.Name {
				t.Fatal("wrong native command")
			}
			ack.OK, ack.CommandResult = true, &commandReceipt{Name: row.Name, Text: "visible"}
			b.dispatch("/ack", ack)
			out := <-results
			if out.Valid() != want || want && (out.ID != row.ID || out.Text != "visible" || out.Started) {
				t.Fatal("unexpected result", out)
			}
		})
	}
}

func TestCCComposerSkillReceipt(t *testing.T) {
	b, v, list := composerFixture(t)
	menu := composerMenuTest(t, b, v, list)
	row := menu.Items[3]
	reply := make(chan session.CommandResult, 1)
	go func() {
		r, _ := b.RunCommand(t.Context(), session.RunCommand{SessionID: v.ID, Project: v.Project, ID: row.ID, Confirmed: true})
		reply <- r
	}()
	c := takeCommand(t, b, v)
	v.Key, v.CommandList = c.Key, list
	if b.dispatch("/composer/arm", v) == nil {
		t.Fatal("missing arm")
	}
	v.Turn = &turn{TID: "skill", State: "running"}
	b.dispatch("/turn", v)
	v.OK, v.CommandResult = true, &commandReceipt{Name: row.Name, TID: "skill"}
	b.dispatch("/ack", v)
	if result := <-reply; !result.Valid() || !result.Started || result.Text != "" {
		t.Fatal("missing native turn")
	}
}

func TestCCComposerPrediction(t *testing.T) {
	for _, tc := range []string{"answer", "no answer", "command", "other turn", "new turn", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			b, v, _ := composerFixture(t)
			q := session.Predict{SessionID: v.ID, Project: v.Project, TurnID: "first"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reply := make(chan session.Prediction, 1)
			go func() {
				out, _ := b.Predict(ctx, q)
				reply <- out
			}()
			c := takeCommand(t, b, v)
			if c.Op != "predict" || c.TID != "first" || c.Text != "" {
				t.Fatal("not a prediction")
			}
			b.mu.Lock()
			e := b.live(v.ID)
			busy := e.job != nil || e.history != nil
			b.mu.Unlock()
			if busy {
				t.Fatal("prediction took send or history slot")
			}
			if _, err := b.Predict(ctx, q); err == nil {
				t.Fatal("concurrent prediction")
			}
			v.Key = c.Key
			if b.dispatch("/composer/arm", v) == nil || b.dispatch("/composer/arm", v) != nil {
				t.Fatal("missing arm or replay")
			}
			p := session.Prediction{SessionID: q.SessionID, Project: q.Project, TurnID: q.TurnID, Text: "再检查一下"}
			switch tc {
			case "command":
				p.Text = "/compact"
			case "other turn":
				p.TurnID = "wrong"
			case "new turn":
				v.Turn = &turn{TID: "another", State: "running"}
				b.dispatch("/turn", v)
			case "cancel":
				cancel()
			case "no answer":
				p.Text = ""
			}
			v.OK, v.Prediction = true, &p
			b.dispatch("/ack", v)
			result := <-reply
			if (tc == "answer" || tc == "no answer") != result.Valid() || result.Valid() && result != p {
				t.Fatal("invalid prediction accepted or valid one lost", result)
			}
		})
	}
}

func TestCCComposerRejectsUnauthorized(t *testing.T) {
	b, v, _ := composerFixture(t)
	for _, tc := range []string{"project", "session", "unconfirmed", "unavailable", "running"} {
		q := session.RunCommand{SessionID: v.ID, Project: v.Project, ID: strings.Repeat("a", 64), Confirmed: true}
		switch tc {
		case "project":
			q.Project = "other"
		case "session":
			q.SessionID = otherID
		case "unconfirmed":
			q.Confirmed = false
		case "unavailable":
			v.CanCommands, v.CanPredict = false, false
			b.dispatch("/poll", v)
		case "running":
			v.CanCommands, v.CanPredict = true, true
			b.dispatch("/poll", v)
			v.Turn = &turn{TID: "running", State: "running"}
			b.dispatch("/turn", v)
		}
		if _, err := b.RunCommand(t.Context(), q); err == nil {
			t.Fatal("ran command", tc)
		}
		if !q.Confirmed {
			continue
		}
		if _, err := b.Commands(t.Context(), session.CommandsRead{SessionID: q.SessionID, Project: q.Project}); err == nil {
			t.Fatal("listed commands", tc)
		}
		if _, err := b.Predict(t.Context(), session.Predict{SessionID: q.SessionID, Project: q.Project, TurnID: v.Turn.TID}); err == nil {
			t.Fatal("predicted", tc)
		}
	}
	if len(b.opening) != 0 {
		t.Fatal("woke a dormant session")
	}
}
