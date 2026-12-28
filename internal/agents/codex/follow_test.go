package codex

import (
	"context"
	"os"
	"testing"
	"time"

	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func TestCancelledFollowRevalidatesWithoutLosingApproval(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.cfg.DiscoverProjects = true
	c.cfg.Generation = "temporary"
	row := nativeProject{ID: f.project.Native, Name: f.project.Name, Roots: []struct{ Path string }{{Path: f.project.Dir}}}
	projects := []nativeProject{row}
	p := discoveredScope(c.cfg, projects)[0]
	s := c.bind(p, tid)
	s.syncTurn(turn{ID: "active", Status: "inProgress"})
	sendEvent(c, "item/commandExecution/requestApproval", object{"threadId": tid, "turnId": "active", "itemId": "cmd", "command": "echo fixture", "cwd": p.Dir}, "5")
	if len(s.pending) != 1 {
		t.Fatal("native approval missing")
	}
	ref := s.pending[0].msg.Ref
	type result struct {
		payload any
		err     error
	}
	read := func(ctx context.Context, follow bool) <-chan result {
		ch := make(chan result, 1)
		go func() {
			v, err := c.Read(ctx, session.Read{SessionID: prefix + tid, TurnID: "active", Step: -1, Follow: follow})
			ch <- result{v, err}
		}()
		return ch
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := read(ctx, true)
	slow := f.next("project/list")
	cancel()
	if r := <-first; r.err == nil || r.payload != nil {
		t.Fatal("cancelled read returned data")
	}
	c.mu.Lock()
	retained := c.states[tid] == s && s.checked.IsZero()
	c.mu.Unlock()
	if !retained {
		t.Fatal("lost state or extended membership without validation")
	}
	slow.reply(object{"data": projects})
	// An ordinary request on the new cursor must not reuse the expired
	// check. The fixture fails if no fresh catalog request arrives.
	second := read(t.Context(), false)
	f.next("project/list").reply(object{"data": projects})
	r := <-second
	if card, ok := r.payload.(approval.Request); r.err != nil || !ok || card.Ref != ref {
		t.Fatal("pending request replaced after cancelled follow", r.err)
	}

	c.mu.Lock()
	s.checked = time.Time{}
	c.mu.Unlock()
	third := read(t.Context(), true)
	f.next("project/list").reply(object{"data": []nativeProject{}})
	if r := <-third; r.err == nil || r.payload != nil {
		t.Fatal("removed project returned data")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[tid] != nil {
		t.Fatal("removed project retained access")
	}
}

func TestCancelledFollowDoesNotPreserveInvalidSocket(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	c.cfg.DiscoverProjects = true
	c.bind(f.project, tid).syncTurn(turn{ID: "active", Status: "inProgress"})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, e := c.Read(ctx, session.Read{SessionID: prefix + tid, TurnID: "active", Step: -1, Follow: true})
		result <- e
	}()
	f.next("project/list")
	if err := os.Rename(c.cfg.Socket, c.cfg.Socket+".old"); err != nil {
		t.Fatal(err)
	}
	cancel()
	if e := <-result; e == nil {
		t.Fatal("invalid socket returned data")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.states[tid] != nil {
		t.Fatal("invalid socket retained a session")
	}
}
