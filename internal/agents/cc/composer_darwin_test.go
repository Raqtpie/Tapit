//go:build darwin && cc_offline

package cc

import (
	"context"
	"testing"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Load the actual production plugin in an isolated HOME with the same
// loopback-only transport and synthetic desktop tools as TestOfflineClaude.
func TestOfflineClaudeComposer(t *testing.T) {
	runOfflineClaude(t, desktopTrial{parent: "claude-sonnet-4-6", ask: true, composer: true})
}

func offlineComposer(t *testing.T, ctx context.Context, b *bridge, read session.Read, project string, wait func(string, func() bool)) {
	current := func() message.Delta {
		result, _ := b.Read(ctx, read)
		d, _ := result.(message.Delta)
		return d
	}
	original := current().TurnID
	wait("composer heartbeat", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		e := b.live(read.SessionID)
		return e != nil && e.canCommands && e.canPredict
	})
	q := session.Predict{SessionID: read.SessionID, Project: project, TurnID: original}
	if p, err := b.Predict(ctx, q); err != nil || p.Text != "Ready" || current().TurnID != original {
		t.Fatalf("prediction %+v %v", p, err)
	}
	menu, err := b.Commands(ctx, session.CommandsRead{SessionID: q.SessionID, Project: project})
	if err != nil {
		t.Fatal("menu", err)
	}
	rows := make(map[string]session.Command)
	for _, item := range menu.Items {
		rows[item.Name] = item
	}
	if rows["context"].Source != "builtin" || rows["compact"].Source != "builtin" || rows["sample-tapit"].Source != "user" {
		t.Fatalf("missing commands in %+v", rows)
	}
	invoke := func(name, args string) session.CommandResult {
		t.Helper()
		r, err := b.RunCommand(ctx, session.RunCommand{SessionID: q.SessionID, Project: project, ID: rows[name].ID, Args: args, Confirmed: true})
		if err != nil {
			t.Fatalf("%s failed, turn changed %v: %v", name, current().TurnID != original, err)
		}
		return r
	}
	if result := invoke("context", ""); result.Text == "" || result.Started || current().TurnID != original {
		t.Fatal("context did not return a display-only result")
	}
	if result := invoke("sample-tapit", "layout"); !result.Started {
		t.Fatal("missing skill turn receipt")
	}
	wait("skill turn", func() bool {
		d := current()
		return d.TurnID != original && d.Final && d.Text == "Ready"
	})
	if _, err := b.Predict(ctx, q); err == nil {
		t.Fatal("predicted from stale turn")
	}
	menu, err = b.Commands(ctx, session.CommandsRead{SessionID: q.SessionID, Project: project})
	if err != nil {
		t.Fatal("refresh commands", err)
	}
	for _, item := range menu.Items {
		rows[item.Name] = item
	}
	if result := invoke("compact", "preserve the sample"); !result.Valid() || result.Started || result.Text == "" {
		t.Fatal("missing compact receipt")
	}
}
