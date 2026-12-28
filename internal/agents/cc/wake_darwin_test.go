package cc

import (
	"testing"
	"testing/synctest"
	"time"

	"tapit/protocol/approval"
)

func TestWakeStatusUsesLiveCCEngineOnly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Write")
		b, id := f.b, f.mod.ID
		e := b.engines[id]
		check := func(want approval.Ref, notice bool) {
			t.Helper()
			turn, ref, desktop, err := b.WakeStatus(t.Context(), id)
			if turn != f.mod.TID || ref != want || desktop != notice || err != nil {
				t.Fatalf("unexpected wait %q %+v %t %v", turn, ref, desktop, err)
			}
		}
		f.mod.DesktopWait = true
		b.handle("/poll", f.mod)
		check(approval.Ref{}, false)
		b.handle("/poll", f.mod)
		check(approval.Ref{}, true)
		e.question = &pendingQuestion{}
		e.question.req.TurnID = f.mod.TID
		check(approval.Ref{}, false)
		e.question = nil
		card := f.pending()
		b.cli.running = map[string]*cliRun{id: {}}
		check(card.Ref, false)
		check(card.Ref, false)
		if !b.cli.running[id].used.IsZero() || e.ask.choice != "" || e.job != nil || len(b.opening) != 0 {
			t.Fatal("background observation affected the host")
		}
		e.ask.lease = time.Now().Add(-time.Second)
		check(approval.Ref{}, false)
		e.seen = time.Now().Add(-time.Minute)
		if _, ref, desktop, err := b.WakeStatus(t.Context(), id); err == nil || ref.Valid() || desktop {
			t.Fatal("inactive engine leaked old state")
		}
	})
}
