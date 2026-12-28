package cc

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"tapit/internal/agents"
	"tapit/internal/platform/filelock"
	"tapit/protocol/approval"
	"tapit/protocol/session"
)

func holdPendingDir(t *testing.T, b *bridge) func() {
	t.Helper()
	f, err := os.Open(filepath.Dir(b.cfg.Socket))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	release, err := filelock.LockDir(f, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return release
}

// With a synthetic, contended registration lock the operation is sleeping
// on the fake clock. Unrelated engine state must still be available.
func assertBridgeAvailable(t *testing.T, b *bridge) {
	t.Helper()
	synctest.Wait()
	if !b.mu.TryLock() {
		t.Fatal("bridge locked during I/O")
	}
	b.mu.Unlock()
}

func TestBridgeIOConcurrentDecisionAndRetirement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Edit")
		card := f.pending()
		release := holdPendingDir(t, f.b)
		pending := f.phone(card, "once")
		assertBridgeAvailable(t, f.b)
		if err := f.b.Decide(t.Context(), approval.Decision{Ref: card.Ref, Choice: "once"}); !errors.Is(err, agents.ErrApprovalUnavailable) {
			t.Fatal("second phone gained a concurrent decision", err)
		}
		closed := make(chan any, 1)
		go func() { closed <- f.b.dispatch("/native-close", f.mod) }()
		assertBridgeAvailable(t, f.b)
		f.noCard()
		release()
		if <-closed == nil {
			t.Fatal("desktop could not close the request")
		}
		if err := <-pending; err == nil {
			t.Fatal("phone committed after desktop took over")
		}
		if got := f.b.nativeReviewStep(t.Context(), f.request, 43); got["choice"] == "once" {
			t.Fatal("retired decision escaped to the hook")
		}
		if len(f.b.retired) != 0 || len(f.b.retiring) != 0 {
			t.Fatal("retired guard retained")
		}
	})
}

func TestBridgeIOContinuationCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, v, q := continuationFixture(t, t.TempDir(), turn{TID: "original", State: "cancelled"})
		release := holdPendingDir(t, b)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() { result <- b.Continue(ctx, q) }()
		synctest.Wait()
		dispatch := make(chan any, 1)
		go func() { dispatch <- b.dispatch("/poll", v) }()
		assertBridgeAvailable(t, b)
		if _, ok := b.dispatch("/poll", v).(command); ok {
			t.Fatal("second poll dispatched during marker creation")
		}
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation: %v", err)
		}
		release()
		if _, ok := (<-dispatch).(command); ok {
			t.Fatal("cancelled continuation handed off")
		}
		if b.engines[v.ID].job != nil {
			t.Fatal("stale job")
		}
	})
}

func TestBridgeIOSnapshotAndIndex(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, v := recoveryFixture(t)
		v.Rows = []session.Info{*v.Self}
		release := holdPendingDir(t, b)
		result := make(chan any, 1)
		go func() { result <- b.dispatch("/index", v) }()
		assertBridgeAvailable(t, b)
		if b.dispatch("/poll", v) == nil {
			t.Fatal("unrelated heartbeat failed")
		}
		release()
		if <-result == nil {
			t.Fatal("index update failed")
		}
	})
}

type delayedPlanResponse struct {
	*httptest.ResponseRecorder
	flush chan struct{}
	ready chan struct{}
	err   error
}

func (w *delayedPlanResponse) FlushError() error {
	close(w.ready)
	<-w.flush
	return w.err
}

func TestBridgeIOPlanDoneDuringFlush(t *testing.T) {
	for _, scenario := range []string{"success", "error", "new-engine"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Write")
				b, v := f.b, f.mod
				b.cfg.DesktopModes = true
				e := b.engines[v.ID]
				e.current = turn{TID: v.TID, State: "completed"}
				e.mode = observedMode{value: "plan", available: true, version: 1}
				p := b.cfg.Projects[0]
				x := &planExit{id: v.ID, sid: v.SID, project: v.Project, path: p.Path, identity: hintIdentity(p),
					pid: v.peerPID, stage: "waiting", dispatched: true, armed: true,
					key: "test", version: 1, hook: t.Context(), ready: make(chan struct{}), decision: "exit", prompt: "prompt", handshake: time.Now()}
				x.signal()
				e.exit = x
				w := &delayedPlanResponse{ResponseRecorder: httptest.NewRecorder(), flush: make(chan struct{}), ready: make(chan struct{})}
				if scenario == "error" {
					w.err = errors.New("synthetic I/O failure")
				}
				delivered := make(chan bool, 1)
				go func() { delivered <- b.waitPlanHook(t.Context(), x, w, planHookNote{SID: v.SID, Prompt: x.prompt}) }()
				select {
				case <-w.ready:
				case <-delivered:
					t.Fatal("reply did not reach writer")
				}
				assertBridgeAvailable(t, b)
				v.Key = x.key
				v.OK = true
				if b.dispatch("/plan/done", v) == nil || b.dispatch("/plan/done", v) != nil {
					t.Fatal("did not accept exactly one done")
				}
				if e.planReceipt != (planReceipt{}) {
					t.Fatal("receipt before flush")
				}
				if scenario == "new-engine" {
					b.mu.Lock()
					e.clearPlanExit()
					b.mu.Unlock()
				}
				close(w.flush)
				if !<-delivered {
					t.Fatal("missing native reply")
				}
				if got := e.planReceipt != (planReceipt{}); got != (scenario == "success") {
					t.Fatal("incorrect receipt", got)
				}
			})
		})
	}
}
