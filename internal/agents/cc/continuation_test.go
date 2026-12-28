//go:build darwin || linux

package cc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// These tests drive the in-process Go dispatcher directly. No listener,
// Desktop, subprocess or real profile participates in a test.
func continuationFixture(t *testing.T, root string, last turn) (*bridge, event, session.Continue) {
	t.Helper()
	// Match the actual private registration directory under any test umask.
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	cfg := settings{Socket: filepath.Join(root, "test.sock"), Projects: []project{{ID: "p"}}}
	if err := save(filepath.Join(root, "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	row := session.Info{ID: chatID, Project: "p"}
	e := &engine{project: row.Project, sid: "test-engine", current: last, seen: time.Now()}
	b := &bridge{
		cfg: cfg, engines: map[string]*engine{row.ID: e}, index: map[string]session.Info{row.ID: row},
	}
	v := event{Self: &row, ID: row.ID, Project: row.Project, SID: e.sid, Turn: &last}
	return b, v, session.Continue{Target: session.Target{SessionID: row.ID, TurnID: last.TID}}
}

func dispatchContinuation(t *testing.T, b *bridge, v event, q session.Continue) (command, <-chan error, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- b.Continue(ctx, q) }()
	for {
		b.mu.Lock()
		if b.engines[v.ID].job != nil {
			cmd, _ := b.handle("/poll", v).(command)
			b.mu.Unlock()
			return cmd, done, cancel
		}
		b.mu.Unlock()
		select {
		case err := <-done:
			t.Fatalf("unexpected early exit %v", err)
		case <-time.After(time.Millisecond):
		}
	}
}

func ackContinuation(t *testing.T, b *bridge, v event, cmd command, ok bool) {
	t.Helper()
	v.Key, v.OK = cmd.Key, ok
	b.mu.Lock()
	defer b.mu.Unlock()
	if cmd.Op != "continue" || b.handle("/ack", v) == nil {
		t.Fatal("expected a dispatched continuation")
	}
}

func TestContinuationClosedOnAnotherPhoneAndFreshDaemon(t *testing.T) {
	root := t.TempDir()
	last := turn{TID: "stopped", State: "cancelled"}
	b, v, q := continuationFixture(t, root, last)
	read := func(host *bridge, blocked bool) {
		t.Helper()
		reply, err := host.Read(t.Context(), session.Read{SessionID: q.SessionID, Step: -1})
		d, ok := reply.(message.Delta)
		if err != nil || !ok || !d.Final || d.State != "cancelled" || d.ContinuationBlocked != blocked {
			t.Fatalf("read terminal state %v (%v), wanted blocked=%t", reply, err, blocked)
		}
	}
	read(b, false)
	cmd, done, _ := dispatchContinuation(t, b, v, q)
	ackContinuation(t, b, v, cmd, false)
	if <-done == nil {
		t.Fatal("expected unsuccessful receipt")
	}
	read(b, true)
	for _, op := range []string{"/end", "/poll"} {
		for _, same := range []bool{true, false} {
			restored, report, _ := continuationFixture(t, root, turn{})
			terminal := last
			if !same {
				terminal.TID = "unrelated"
			}
			report.Turn = &terminal
			if restored.dispatch(op, report) == nil {
				t.Fatalf("replay via %s was not accepted", op)
			}
			read(restored, same)
		}
	}
}

func TestExplicitDesktopPromptRefusal(t *testing.T) {
	b, v, q := continuationFixture(t, t.TempDir(), turn{TID: "declined", State: "cancelled"})
	cmd, done, _ := dispatchContinuation(t, b, v, q)
	v.NotSubmitted = true
	v.Key = "stale"
	b.mu.Lock()
	accepted := b.handle("/ack", v)
	b.mu.Unlock()
	if accepted != nil {
		t.Fatal("accepted a negative receipt for another request")
	}
	ackContinuation(t, b, v, cmd, false)
	if err := <-done; !errors.Is(err, agents.ErrPromptNotSubmitted) {
		t.Fatalf("missing host refusal: %v", err)
	}
	if b.engines[v.ID].canContinue(q.TurnID) {
		t.Fatal("a rejected continuation can still be replayed")
	}
}

func TestDesktopContinuationAtMostOnce(t *testing.T) {
	for _, last := range []turn{
		{TID: "cancelled-original", State: "cancelled"},
		{TID: "expired-original", State: "completed", ApprovalExpired: true, ExpiredCall: "test-call"},
	} {
		for _, receipt := range []string{"ok", "lost", "negative"} {
			t.Run(last.TID+"/"+receipt, func(t *testing.T) {
				root := t.TempDir()
				b, v, q := continuationFixture(t, root, last)
				cmd, done, cancel := dispatchContinuation(t, b, v, q)
				if cmd.Op != "continue" || cmd.TID != last.TID || cmd.ID != v.ID || cmd.Text == "" || cmd.Answer != nil {
					t.Fatal("missing fresh user turn")
				}
				// A second handset cannot dispatch while the first is outstanding.
				if err := b.Continue(t.Context(), q); !errors.Is(err, agents.ErrContinuationUnavailable) {
					t.Fatalf("duplicate request not reported as undispatched: %v", err)
				}
				if receipt == "lost" {
					cancel()
				} else {
					ackContinuation(t, b, v, cmd, receipt == "ok")
				}
				if err := <-done; (err == nil) != (receipt == "ok") || errors.Is(err, agents.ErrContinuationUnavailable) {
					t.Fatal("unexpected ack", err)
				}
				// Late duplicate terminal state must not clear the in-memory guard.
				b.handle("/end", v)
				if b.engines[v.ID].canContinue(last.TID) || b.engines[v.ID].current.ApprovalExpired {
					t.Fatal("late terminal event enabled the same turn")
				}
				// A fresh bridge only receives the stale terminal event. The
				// durable marker must still prevent another message.
				restarted, after, same := continuationFixture(t, root, last)
				cmd, done, _ = dispatchContinuation(t, restarted, after, same)
				if cmd.Op != "" || <-done == nil {
					t.Fatal("replayed after restart")
				}
				newTurn := turn{TID: "new-terminal", State: "cancelled"}
				restarted.engines[v.ID].update(newTurn)
				after.Turn = &newTurn
				same.TurnID = newTurn.TID
				cmd, done, _ = dispatchContinuation(t, restarted, after, same)
				ackContinuation(t, restarted, after, cmd, true)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				files, _ := filepath.Glob(filepath.Join(root, ".continuation-*"))
				if len(files) != 1 || strings.Contains(files[0], chatID) {
					t.Fatal("expected one opaque marker")
				}
				raw, err := os.ReadFile(files[0])
				if err != nil || len(raw) != 32 || strings.Contains(string(raw), newTurn.TID) {
					t.Fatal("unexpected marker format")
				}
				if err := os.Remove(filepath.Join(root, "enabled")); err != nil {
					t.Fatal(err)
				}
				if err := removePending(root); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(files[0]); !os.IsNotExist(err) {
					t.Fatal("marker left on disconnect")
				}
			})
		}
	}
}

func TestDesktopContinuationRacesAcrossBridges(t *testing.T) {
	root := t.TempDir()
	last := turn{TID: "turn", State: "cancelled"}
	b1, v1, q := continuationFixture(t, root, last)
	b2, v2, _ := continuationFixture(t, root, last)
	// Two live consumers may briefly overlap while the daemon is cycling.
	for _, b := range []*bridge{b1, b2} {
		b.engines[q.SessionID].job = &command{Op: "continue", TID: q.TurnID, reply: make(chan event, 1)}
	}
	dispatch := make(chan bool, 2)
	for b, v := range map[*bridge]event{b1: v1, b2: v2} {
		go func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			_, ok := b.handle("/poll", v).(command)
			dispatch <- ok
		}()
	}
	if <-dispatch == <-dispatch {
		t.Fatal("expected exactly one dispatch across bridges")
	}
}

func TestDesktopContinuationRechecksHeartbeat(t *testing.T) {
	for _, risk := range []string{"other-turn", "still-running", "missing", "pending-call", "native-pending", "question", "refusal", "cancelled-before-poll"} {
		t.Run(risk, func(t *testing.T) {
			last := turn{TID: "turn", State: "cancelled"}
			b, v, q := continuationFixture(t, t.TempDir(), last)
			failed := v
			switch risk {
			case "other-turn":
				failed.Turn = &turn{TID: "other", State: "cancelled"}
			case "still-running":
				failed.Turn = &turn{TID: last.TID, State: "running"}
			case "missing":
				failed.Turn = nil
			case "pending-call":
				failed.PendingCall = "active"
			case "native-pending":
				failed.NativePending = true
			case "question":
				failed.Question = &questionReport{TID: last.TID}
			case "refusal":
				failed.Turn = &turn{TID: last.TID, State: "cancelled", ContinuationBlocked: true}
			case "cancelled-before-poll":
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if err := b.Continue(ctx, q); err == nil {
					t.Fatal("sent cancelled request")
				}
			}
			if risk != "cancelled-before-poll" {
				cmd, done, _ := dispatchContinuation(t, b, failed, q)
				if cmd.Op != "" || <-done == nil {
					t.Fatal("dispatched before confirmation")
				}
			}
			if risk == "refusal" {
				b.handle("/end", v)
				if b.engines[v.ID].canContinue(last.TID) {
					t.Fatal("stale terminal replay after refusal")
				}
				return
			}
			cmd, done, _ := dispatchContinuation(t, b, v, q)
			ackContinuation(t, b, v, cmd, true)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDesktopContinuationAfterExplicitDenial(t *testing.T) {
	root := t.TempDir()
	last := turn{TID: "turn", State: "running"}
	b, v, q := continuationFixture(t, root, last)
	e := b.engines[v.ID]
	ref := approval.Ref{SessionID: v.ID, TurnID: last.TID, InstanceID: "i", CallID: "c", ApprovalID: "a"}
	e.ask = &challenge{req: approval.Request{Ref: ref, HostManaged: true, Details: &approval.Details{Operation: "create", TargetKind: "file", Target: "synthetic.txt", Negative: "decline"}}, done: make(chan struct{})}
	e.ask.renew()
	d := approval.Decision{Ref: ref, Choice: "deny"}
	d.ApprovalID = "old"
	if err := b.Decide(t.Context(), d); err == nil || e.current.ContinuationBlocked {
		t.Fatal("stale refusal changed current turn")
	}
	d.Ref = ref
	if err := b.Decide(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	last.State = "cancelled"
	v.Turn = &last
	b.handle("/end", v)
	if e.canContinue(last.TID) || !errors.Is(b.Continue(t.Context(), q), agents.ErrContinuationUnavailable) {
		t.Fatal("denial was treated as an interruption")
	}
	restarted, after, same := continuationFixture(t, root, last)
	cmd, done, _ := dispatchContinuation(t, restarted, after, same)
	if cmd.Op != "" || !errors.Is(<-done, agents.ErrContinuationUnavailable) {
		t.Fatal("denial lost across restart")
	}
}

func TestDesktopContinuationStorageRequiresLiveRegistration(t *testing.T) {
	for _, changed := range []string{"removed", "replaced", "unknown-file"} {
		t.Run(changed, func(t *testing.T) {
			root := t.TempDir()
			b, v, q := continuationFixture(t, root, turn{TID: "test", State: "cancelled"})
			registration := filepath.Join(root, "enabled")
			var marker string
			switch changed {
			case "removed":
				if err := os.Remove(registration); err != nil {
					t.Fatal(err)
				}
			case "replaced":
				if err := save(registration, settings{Socket: filepath.Join(root, "other.sock")}); err != nil {
					t.Fatal(err)
				}
			case "unknown-file":
				cmd, done, _ := dispatchContinuation(t, b, v, q)
				ackContinuation(t, b, v, cmd, true)
				if err := <-done; err != nil {
					t.Fatal(err)
				}
				files, err := filepath.Glob(filepath.Join(root, ".continuation-*"))
				if err != nil || len(files) != 1 {
					t.Fatal("missing original digest")
				}
				marker = files[0]
				if err := os.WriteFile(marker, []byte("foreign"), 0600); err != nil {
					t.Fatal(err)
				}
				b, v, q = continuationFixture(t, root, turn{TID: "new", State: "cancelled"})
			}
			cmd, done, _ := dispatchContinuation(t, b, v, q)
			if cmd.Op != "" || <-done == nil {
				t.Fatal("sent without valid local registration or marker")
			}
			if marker != "" {
				if err := os.Remove(registration); err != nil {
					t.Fatal(err)
				}
				if err := removePending(root); err == nil {
					t.Fatal("unknown file removed")
				}
				raw, err := os.ReadFile(marker)
				if err != nil || string(raw) != "foreign" {
					t.Fatal("foreign file changed")
				}
			}
		})
	}
}

func TestDesktopContinuationRequiresVerifiedTerminalState(t *testing.T) {
	for _, last := range []turn{
		{TID: "pending", State: "running"},
		{TID: "idle", State: "cancelled"},
		{TID: "done", State: "completed"},
		{TID: "error", State: "failed"},
		{TID: "empty", State: "completed", ApprovalExpired: true},
		{TID: "partial", State: "cancelled", Snapshot: true},
		{TID: "declined", State: "cancelled", ContinuationBlocked: true},
	} {
		e := &engine{current: last}
		if e.canContinue(last.TID) {
			t.Fatalf("unexpected continuation %s", last.TID)
		}
	}
	// A fresh bridge cannot infer expiry from the Mod's old terminal event
	// alone. The original live, unanswered approval was never observed.
	e := new(engine)
	e.update(turn{TID: "unknown", State: "completed", ApprovalExpired: true, ExpiredCall: "call"})
	if e.canContinue("unknown") || e.current.ApprovalExpired {
		t.Fatal("reconstructed an expiry from insufficient evidence")
	}
}
