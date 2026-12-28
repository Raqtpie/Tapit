//go:build darwin

package cc

import (
	"slices"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
	"testing"
	"testing/synctest"
	"time"
)

func testDesktopSignal(t *testing.T, f *nativeFixture, want bool) {
	t.Helper()
	for _, ask := range []bool{false, true} {
		raw, err := f.b.Read(t.Context(), session.Read{SessionID: f.mod.ID, Step: -1, IncludeDesktopApproval: ask})
		d, ok := raw.(message.Delta)
		if err != nil || !ok || !d.Valid() || d.DesktopApprovalPending != (ask && want) {
			t.Fatalf("desktop signal opt-in %v, want %v got %+v %v", ask, want, raw, err)
		}
	}
}

func TestDesktopWaitSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Write")
		f.b.cfg.WriteRoot = ""
		f.b.cfg.UserPlugin = false
		if !slices.Contains(f.b.Capabilities(), "approval.desktop-prompt") || slices.Contains(f.b.Capabilities(), "approval.decision") {
			t.Fatal("wrong desktop capability")
		}
		poll := func(v event) {
			t.Helper()
			out, ok := f.b.handle("/poll", v).(map[string]any)
			if !ok || out["desktopWait"] != true {
				t.Fatal("missing handshake")
			}
			time.Sleep(250 * time.Millisecond)
		}
		poll(f.mod)
		testDesktopSignal(t, f, false)
		f.mod.DesktopWait = true
		poll(f.mod)
		testDesktopSignal(t, f, false)
		poll(f.mod)
		testDesktopSignal(t, f, true)
		if f.b.engines[f.mod.ID].ask != nil || engineActivity(f.b.engines[f.mod.ID]) != session.Running {
			t.Fatal("informational signal minted an approval")
		}
		stale := f.mod
		stale.Turn = &turn{State: "running", TID: "unrelated"}
		poll(stale)
		testDesktopSignal(t, f, false)
		poll(f.mod)
		testDesktopSignal(t, f, false)
		poll(f.mod)
		testDesktopSignal(t, f, true)
		f.mod.peerPID++
		poll(f.mod)
		testDesktopSignal(t, f, false)
		poll(f.mod)
		testDesktopSignal(t, f, true)
		time.Sleep(modeTTL)
		testDesktopSignal(t, f, false)
		poll(f.mod)
		testDesktopSignal(t, f, false)
		poll(f.mod)
		testDesktopSignal(t, f, true)
		f.mod.DesktopWait = false
		poll(f.mod)
		testDesktopSignal(t, f, false)
		f.mod.DesktopWait = true
		poll(f.mod)
		poll(f.mod)
		testDesktopSignal(t, f, true)
		done := f.mod
		done.Turn = &turn{TID: f.mod.TID, State: "completed"}
		if f.b.handle("/end", done) == nil {
			t.Fatal("missing end")
		}
		testDesktopSignal(t, f, false)
		poll(f.mod)
		poll(f.mod)
		testDesktopSignal(t, f, false)
	})
}

func TestDesktopWaitPriorities(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Bash")
		f.mod.DesktopWait = true
		poll := func() { f.b.handle("/poll", f.mod) }
		poll()
		poll()
		testDesktopSignal(t, f, true)
		e := f.b.engines[f.mod.ID]
		e.exit = &planExit{}
		testDesktopSignal(t, f, false)
		e.exit = nil
		e.question = &pendingQuestion{}
		e.question.req.TurnID = e.current.TID
		testDesktopSignal(t, f, false)
		e.question = nil
		e.job = &command{Op: "stop"}
		testDesktopSignal(t, f, false)
		e.job = nil
		card := f.pending()
		poll()
		poll()
		if f.read().Ref != card.Ref || f.b.desktopWaiting(e, f.mod.ID) {
			t.Fatal("desktop signal obscured actionable card")
		}
		ack := f.phone(card, "once")
		f.exchange("once")
		f.request.Received = "once"
		f.exchange("received")
		if err := <-ack; err != nil {
			t.Fatal(err)
		}
		// A separately timed wait can occur inside an already confirmed
		// Bash call while the Mod is still observing the same native tool.
		poll()
		testDesktopSignal(t, f, false)
		poll()
		testDesktopSignal(t, f, true)
		if err := f.b.Decide(t.Context(), approval.Decision{Ref: card.Ref, Choice: "once"}); err == nil {
			t.Fatal("old ref actionable")
		}
		f.mod.NativeIdle = true
		poll()
		testDesktopSignal(t, f, false)
	})
}
