//go:build !windows

package cc

import (
	"slices"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestStopAllRequiresOptInAndLiveSupport(t *testing.T) {
	for _, grant := range []bool{false, true} {
		_, b, v := isolatedScope(t, func(a *Adapter) { a.StopAll = grant })
		q := session.Stop{Target: session.Target{SessionID: v.ID, TurnID: "turn"}, All: true}
		v.Turn = &turn{TID: q.TurnID, State: "running"}
		b.handle("/poll", v)
		if slices.Contains(b.Capabilities(), "session.stop.all") || b.Stop(t.Context(), q) == nil {
			t.Fatal("old Mod accepted a tree stop")
		}
		v.StopAll = true
		b.handle("/poll", v)
		if slices.Contains(b.Capabilities(), "session.stop.all") != grant {
			t.Fatal("bad advertised scope")
		}
		if !grant {
			if b.Stop(t.Context(), q) == nil {
				t.Fatal("implicit authorization")
			}
			continue
		}
		out := make(chan error, 1)
		go func() { out <- b.Stop(t.Context(), q) }()
		var stop command
		for i := 0; i < 500; i++ {
			b.mu.Lock()
			stop, _ = b.handle("/poll", v).(command)
			b.mu.Unlock()
			if stop.Op != "" {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if stop.Op != "stopAll" || stop.TID != "turn" {
			t.Fatal("wrong dispatch")
		}
		v.Key, v.OK = stop.Key, true
		b.mu.Lock()
		b.handle("/ack", v)
		b.mu.Unlock()
		if err := <-out; err != nil {
			t.Fatal(err)
		}
		b.engines[v.ID].seen = time.Now().Add(-time.Minute)
		if slices.Contains(b.Capabilities(), "session.stop.all") {
			t.Fatal("advertised dead engine")
		}
	}
}
