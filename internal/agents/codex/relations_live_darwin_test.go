package codex

import (
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Disposable App Server, synthetic project and fixed loopback responder only.
// The private fixture also verifies that attachToSource forks appear under
// their owner but never duplicate it in the ordinary catalog.
func TestIsolatedCodexSideChat(t *testing.T) {
	l := newScopeLabProfile(t, false, false, true)
	c := l.c
	project := c.cfg.Projects[0].ID
	root, err := c.Start(l.ctx, session.Start{Agent: "codex", Project: project, Text: "test parent"})
	if err != nil {
		t.Fatal("parent", err)
	}
	wait := func(id, text string) {
		t.Helper()
		for until := time.Now().Add(12 * time.Second); ; time.Sleep(70 * time.Millisecond) {
			p, e := c.History(l.ctx, session.History{SessionID: id, Reader: "fixture"})
			if e != nil {
				t.Fatal("history", e)
			}
			if n := len(p.Entries); n >= 2 && p.Entries[n-2].Text == text && p.Entries[n-1].Text == "done" {
				return
			}
			if time.Now().After(until) {
				t.Fatal("unfinished fixture turn", len(p.Entries))
			}
		}
	}
	wait(root.ID, "test parent")
	fork := func(side bool) thread {
		t.Helper()
		var reply threadResult
		err := c.call(l.ctx, "thread/fork", object{"threadId": nativeID(root.ID), "attachToSource": side, "excludeTurns": true}, &reply)
		if err != nil || reply.Thread.ID == "" {
			t.Fatal("fork", side, err)
		}
		return reply.Thread
	}
	side := fork(true)
	ordinary := fork(false)
	if side.AttachedToThreadID != nativeID(root.ID) || ordinary.ForkedFromID != nativeID(root.ID) || ordinary.AttachedToThreadID != "" {
		t.Fatal("wrong fork lineage")
	}
	for until := time.Now().Add(12 * time.Second); ; time.Sleep(70 * time.Millisecond) {
		res, e := c.Panel(l.ctx, session.PanelRead{SessionID: root.ID, Project: project})
		if e != nil {
			t.Fatal("panel", e)
		}
		foundSide, foundFork := false, false
		for _, it := range res.Items {
			if it.SessionID == prefix+side.ID {
				if it.Kind != "side" || !it.CanOpen {
					t.Fatal("wrong side target")
				}
				foundSide = true
			}
			if it.SessionID == prefix+ordinary.ID && it.Kind == "fork" {
				foundFork = true
			}
		}
		if foundSide && foundFork {
			break
		}
		if time.Now().After(until) {
			t.Fatalf("missing links side=%t fork=%t", foundSide, foundFork)
		}
	}
	if _, e := c.validateRoot(l.ctx, side.ID); e == nil {
		t.Fatal("side chat appeared in root list")
	}
	if e := c.Send(l.ctx, message.Send{SessionID: prefix + side.ID, Text: "only in side chat"}); e != nil {
		t.Fatal("side chat follow-up", e)
	}
	wait(prefix+side.ID, "only in side chat")
	wait(root.ID, "test parent")
}
