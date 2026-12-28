//go:build !windows

package cc

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func guardedReview(t *testing.T) (*Adapter, *bridge, event, *challenge) {
	t.Helper()
	a, b, v := isolated(t)
	v.Turn = &turn{TID: "original", State: "running"}
	v.TID, v.Call, v.Content, v.Path = "original", "write", "TEST", filepath.Join(b.cfg.WriteRoot, "test.txt")
	v.HostManaged, v.PendingCall, v.Review = true, v.Call, &reviewReport{}
	b.handle("/turn", v)
	initial, ok := b.request(t.Context(), v).(map[string]string)
	if !ok || initial["choice"] != "wait" || initial["token"] == "" {
		t.Fatal("no guard negotiation")
	}
	if b.engines[v.ID].ask.open() {
		t.Fatal("approval exposed before token echo")
	}
	v.Review.Token = initial["token"]
	ask := b.challenge(v)
	if ask == nil || !ask.open() {
		t.Fatal("missing guarded approval")
	}
	return a, b, v, ask
}
func restoredBridge(t *testing.T, a *Adapter, v event) *bridge {
	t.Helper()
	a.Shutdown()
	rt, err := a.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b := rt.(*bridge)
	if b.handle("/poll", v) == nil {
		t.Fatal("missing heartbeat on restored host")
	}
	return b
}
func TestNativeReviewCloseRequiresExactInvocation(t *testing.T) {
	_, b, v, first := guardedReview(t)
	out, ok := b.handle("/poll", v).(map[string]any)
	if !ok || out["reviewPrompts"] != true {
		t.Fatal("missing native prompt negotiation")
	}
	for name, mutate := range map[string]func(*event){
		"unrelated engine":  func(v *event) { v.SID = "other" },
		"new turn":          func(v *event) { v.TID = "other" },
		"different call":    func(v *event) { v.Call = "other" },
		"different file":    func(v *event) { v.Path += ".md" },
		"different content": func(v *event) { v.Content += "x" },
		"missing token":     func(v *event) { v.Review = nil },
		"wrong token":       func(v *event) { v.Review = &reviewReport{Token: "other"} },
		"receipt":           func(v *event) { v.Review = &reviewReport{Token: v.Review.Token, Received: "deny"} },
	} {
		foreign := v
		mutate(&foreign)
		if b.dispatch("/review-close", foreign) != nil || !first.open() {
			t.Fatalf("%s retired a pending approval", name)
		}
	}
	if b.dispatch("/review-close", v) == nil || first.open() || first.choice != "deny" {
		t.Fatal("desktop completion did not retire the matching card")
	}
	if _, err := os.Lstat(first.recovery.path); !os.IsNotExist(err) {
		t.Fatal("closed native prompt still recoverable")
	}
	later := v
	later.PendingCall, later.Call, later.Review = "second", "second", &reviewReport{}
	result, ok := b.request(t.Context(), later).(map[string]string)
	if !ok || result["choice"] != "wait" || result["token"] == "" {
		t.Fatal("second challenge not negotiated")
	}
	later.Review.Token = result["token"]
	second := b.challenge(later)
	if second == nil || !second.open() || second.req.Ref == first.req.Ref {
		t.Fatal("missing independent second challenge")
	}
	if b.dispatch("/review-close", v) != nil || !second.open() {
		t.Fatal("delayed retirement removed a new challenge with identical content")
	}
	if err := b.Decide(t.Context(), approval.Decision{Ref: first.req.Ref, Choice: "once"}); !errors.Is(err, agents.ErrApprovalUnavailable) || !second.open() {
		t.Fatal("old approval was applied to new call")
	}
	if b.dispatch("/review-close", later) == nil || second.open() {
		t.Fatal("second call not closed")
	}
}

func TestBridgeImmediateReopen(t *testing.T) {
	a, b, v := isolated(t)
	for i := 0; i < 20; i++ {
		b = restoredBridge(t, a, v)
		if _, err := os.Lstat(b.cfg.Socket); err != nil {
			t.Fatalf("listener %d missing: %v", i, err)
		}
	}
}

func TestApprovalRecoveryPendingMarker(t *testing.T) {
	a, b, v, old := guardedReview(t)
	g := old.recovery
	if st, err := os.Lstat(g.path); err != nil || st.Size() != 0 || st.Mode().Perm() != 0600 || !st.Mode().IsRegular() {
		t.Fatal("pending marker")
	}
	if _, err := b.Read(t.Context(), session.Read{SessionID: v.ID}); err != nil {
		t.Fatal(err)
	}
	b = restoredBridge(t, a, v)
	next := b.challenge(v)
	if next == nil || next.req.Ref == old.req.Ref || !sameReviewDetails(next.req, old.req) || next.req.TurnID != old.req.TurnID || next.req.CallID != old.req.CallID {
		t.Fatal("not a fresh reference to the original call")
	}
	if !errors.Is(b.Decide(t.Context(), approval.Decision{Ref: old.req.Ref, Choice: "once"}), agents.ErrApprovalUnavailable) {
		t.Fatal("old grant landed on new listener")
	}
}

func TestDisconnectRemovesOnlyRevokedPendingMarkers(t *testing.T) {
	a, b, v, ask := guardedReview(t)
	root := a.root()
	if err := save(filepath.Join(root, "install.json"), b.cfg); err != nil {
		t.Fatal(err)
	}
	v.Call, v.Review = "abandoned", &reviewReport{}
	orphan, err := b.prepareGuard(v, ask.target)
	if err != nil {
		t.Fatal(err)
	}
	if removePending(root) == nil {
		t.Fatal("cleaned active registration")
	}
	for _, path := range []string{ask.recovery.path, orphan.path} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal("missing live marker", err)
		}
	}
	// Separate adapter, as in a local disconnect while the daemon is alive.
	// No synthetic project was registered or installed in the host's CLI.
	other := &Adapter{Home: a.Home}
	if err := other.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(root); !os.IsNotExist(err) {
		t.Fatal("left registration behind")
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	next, err := a.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if err := save(filepath.Join(root, "enabled"), next); err != nil {
		t.Fatal(err)
	}
	if _, err := b.prepareGuard(v, ask.target); err == nil {
		t.Fatal("old daemon created marker in replacement registration")
	}
	if err := b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}); err == nil {
		t.Fatal("old approval survived disconnect")
	}
}

func TestPendingCleanupPreservesForeignEntriesAndJournal(t *testing.T) {
	for _, kind := range []string{"uuid", "malformed", "nonempty", "permissions", "directory", "symlink", "hardlink"} {
		t.Run(kind, func(t *testing.T) {
			a, b, _, ask := guardedReview(t)
			path := ask.recovery.path
			journal := filepath.Join(a.root(), "install.json")
			if err := save(journal, b.cfg); err != nil {
				t.Fatal(err)
			}
			a.Shutdown()
			var err error
			switch kind {
			case "uuid":
				path = filepath.Join(a.root(), pendingPrefix+"00000000-0000-0000-0000-000000000000."+strings.Repeat("0", 64))
				err = os.WriteFile(path, nil, 0600)
			case "malformed":
				path += ".bak"
				err = os.WriteFile(path, nil, 0600)
			case "nonempty":
				err = os.WriteFile(path, []byte("keep"), 0600)
			case "permissions":
				err = os.Chmod(path, 0644)
			case "directory":
				if err = os.Remove(path); err == nil {
					err = os.Mkdir(path, 0700)
				}
			case "symlink", "hardlink":
				outside := filepath.Join(a.Home, "keep")
				if err = os.Rename(path, outside); err == nil {
					if kind == "symlink" {
						err = os.Symlink(outside, path)
					} else {
						err = os.Link(outside, path)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if a.Uninstall(t.Context()) == nil {
				t.Fatal("removed unknown marker")
			}
			if after, err := os.Lstat(path); err != nil || !os.SameFile(before, after) {
				t.Fatal("unknown entry changed", err)
			}
			if _, err := os.Lstat(journal); err != nil {
				t.Fatal("lost retry journal", err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := a.Uninstall(t.Context()); err != nil {
				t.Fatal("cannot retry", err)
			}
		})
	}
}

func TestPendingLockSerializesRevocationAndRechecksRegistration(t *testing.T) {
	a, b, v, ask := guardedReview(t)
	v.Review = &reviewReport{}
	waiting := make(chan struct{})
	result := make(chan error, 1)
	err := withPendingDir(a.root(), func(root *os.Root, _ *os.File) error {
		go func() {
			close(waiting)
			_, err := b.prepareGuard(v, ask.target)
			result <- err
		}()
		<-waiting
		select {
		case <-result:
			t.Fatal("creator bypassed cleanup lock")
		case <-time.After(25 * time.Millisecond):
		}
		return root.Remove("enabled")
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; err == nil {
		t.Fatal("published after revocation")
	}
	if err := removePending(a.root()); err != nil {
		t.Fatal("lock not released", err)
	}
}

func TestPendingDirectoryLockReleasedOnProcessExit(t *testing.T) {
	const child = "TAPIT_TEST_CC_PENDING_LOCK"
	if os.Getenv(child) == "hold" {
		err := withPendingDir(".", func(_ *os.Root, _ *os.File) error {
			_, _ = os.Stdout.Write([]byte("locked"))
			_, _ = io.Copy(io.Discard, os.Stdin)
			// Exit without running any of the Go cleanup callbacks.
			os.Exit(0)
			return nil
		})
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestPendingDirectoryLockReleasedOnProcessExit$")
	cmd.Dir = t.TempDir()
	if err := os.Chmod(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd.Env = []string{child + "=hold", "HOME=" + cmd.Dir, "TMPDIR=" + cmd.Dir}
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("locked"))
	if _, err := io.ReadFull(output, buf); err != nil || string(buf) != "locked" {
		t.Fatal("lock holder failed", err)
	}
	before := time.Now()
	if removePending(cmd.Dir) == nil || time.Since(before) > 2*time.Second {
		t.Error("lock contention did not fail promptly")
	}
	_ = input.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := removePending(cmd.Dir); err != nil {
		t.Fatal("lock outlived process", err)
	}
	if entries, err := os.ReadDir(cmd.Dir); err != nil || len(entries) > 0 {
		t.Fatal("unexpected lock artifacts", entries, err)
	}
}

func TestApprovalCannotConsumeReplacedMarker(t *testing.T) {
	_, b, _, ask := guardedReview(t)
	path := ask.recovery.path
	if err := os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}); err == nil {
		t.Fatal("consumed replacement")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("deleted replacement", err)
	}
}
func TestApprovalRecoveryCannotReviveADecision(t *testing.T) {
	for _, choice := range []string{"once", "deny"} {
		t.Run(choice, func(t *testing.T) {
			a, b, v, ask := guardedReview(t)
			// Crash after choosing but before the Mod retrieves the reply.
			b.mu.Lock()
			_, err := b.decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: choice})
			b.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(ask.recovery.path); !os.IsNotExist(err) {
				t.Fatal("decision not consumed first")
			}
			b = restoredBridge(t, a, v)
			if b.challenge(v) != nil {
				t.Fatal("a lost decision was rearmed")
			}
			if !errors.Is(b.Decide(t.Context(), approval.Decision{Ref: ask.req.Ref, Choice: "once"}), agents.ErrApprovalUnavailable) {
				t.Fatal("ref accepted after restart")
			}
			if _, err := os.Lstat(v.Path); !os.IsNotExist(err) {
				t.Fatal("unexpected write")
			}
		})
	}
}
func TestApprovalRecoveryDoesNotFollowReplacedInput(t *testing.T) {
	for _, cause := range []string{"content", "path", "turn", "call", "sid", "created", "new-root", "invalid-token", "removed"} {
		t.Run(cause, func(t *testing.T) {
			a, b, v, ask := guardedReview(t)
			a.Shutdown()
			var err error
			switch cause {
			case "content":
				v.Content = "other"
			case "path":
				v.Path = filepath.Join(filepath.Dir(v.Path), "new.txt")
			case "turn":
				v.Turn.TID = "other"
				v.TID = "other"
			case "call":
				v.Call = "other"
			case "sid":
				v.SID = "other"
			case "created":
				err = os.WriteFile(v.Path, []byte("other"), 0600)
			case "new-root":
				if err = os.Rename(b.cfg.WriteRoot, b.cfg.WriteRoot+".old"); err == nil {
					err = os.Mkdir(b.cfg.WriteRoot, 0700)
				}
			case "invalid-token":
				v.Review.Token = "../enabled"
			case "removed":
				err = os.Remove(ask.recovery.path)
			}
			if err != nil {
				t.Fatal(err)
			}
			b = restoredBridge(t, a, v)
			if b.challenge(v) != nil {
				t.Fatal("pending review transferred")
			}
		})
	}
}
func TestApprovalRecoveryReceiptAndCompetingDecisions(t *testing.T) {
	for _, choice := range []string{"once", "deny"} {
		t.Run(choice, func(t *testing.T) {
			_, b, v, a := guardedReview(t)
			decided := make(chan error, 1)
			go func() { decided <- b.Decide(t.Context(), approval.Decision{Ref: a.req.Ref, Choice: choice}) }()
			select {
			case <-a.done:
			case <-time.After(time.Second):
				t.Fatal("decision not recorded")
			}
			if !errors.Is(b.Decide(t.Context(), approval.Decision{Ref: a.req.Ref, Choice: "deny"}), agents.ErrApprovalUnavailable) {
				t.Fatal("competing decision")
			}
			reply := b.request(t.Context(), v).(map[string]string)
			if reply["choice"] != choice {
				t.Fatal("changed decision")
			}
			select {
			case <-decided:
				t.Fatal("success without receipt")
			default:
			}
			wrong := v
			wrong.Content = "other"
			wrong.Review = &reviewReport{Token: v.Review.Token, Received: choice}
			if b.request(t.Context(), wrong) != nil {
				t.Fatal("unbound receipt")
			}
			v.Review = wrong.Review
			if b.request(t.Context(), v) == nil || <-decided != nil || b.request(t.Context(), v) != nil {
				t.Fatal("invalid or replayed receipt")
			}
		})
	}
}
func TestAbandonedApprovalCannotBeConfirmedLate(t *testing.T) {
	_, b, v, a := guardedReview(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.Decide(ctx, approval.Decision{Ref: a.req.Ref, Choice: "once"}) }()
	select {
	case <-a.done:
	case <-time.After(time.Second):
		t.Fatal("decision not recorded")
	}
	cancel()
	if err := <-done; err == nil || errors.Is(err, agents.ErrApprovalUnavailable) {
		t.Fatal("unconfirmed result", err)
	}
	v.Review.Received = "once"
	if b.request(t.Context(), v) != nil {
		t.Fatal("accepted receipt after cancellation")
	}
}
func TestQuestionDecisionSurvivesOutOfOrderReports(t *testing.T) {
	a, b, v, req, answer := questionFixture(t)
	b.engines[v.ID].question.closed = true
	gap := v
	gap.Question = nil
	b.handle("/poll", gap)
	b.handle("/poll", v)
	if b.engines[v.ID].hasQuestion() {
		t.Fatal("spent question reopened after heartbeat gap")
	}
	v.Question.Token = "fresh-native-dialog"
	b = restoredBridge(t, a, v)
	if !errors.Is(b.Answer(t.Context(), answer), agents.ErrQuestionUnavailable) {
		t.Fatal("old phone answer accepted")
	}
	got, err := b.Read(t.Context(), session.Read{SessionID: v.ID, IncludeQuestion: true})
	if err != nil || got == nil || b.engines[v.ID].question.req.Ref == req.Ref {
		t.Fatal("live host question lost its fresh reference", err)
	}
}

func TestContinueRequiresLastUnansweredExpiredCall(t *testing.T) {
	for _, scenario := range []string{"timeout", "unmatched", "explicit-deny", "explicit-once", "other", "failed", "none", "replayed"} {
		t.Run(scenario, func(t *testing.T) {
			_, b, v, a := guardedReview(t)
			ctx := t.Context()
			if scenario == "explicit-deny" || scenario == "explicit-once" {
				choice := "deny"
				if scenario == "explicit-once" {
					choice = "once"
				}
				b.mu.Lock()
				_, err := b.decide(ctx, approval.Decision{Ref: a.req.Ref, Choice: choice})
				b.mu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
			}
			last := turn{TID: v.TID, State: "completed", Snapshot: true, ApprovalExpired: true, ExpiredCall: v.Call}
			switch scenario {
			case "unmatched":
				last.ExpiredCall = "different"
			case "other":
				b.engines[v.ID].reject()
			case "failed":
				last.State = "failed"
			case "none":
				last.ApprovalExpired = false
			}
			v.Turn = &last
			v.Text = "Tapit approval expired." // Text alone must never enable continuation.
			b.handle("/end", v)
			if scenario == "replayed" {
				b.handle("/end", v)
			}
			data, err := b.Read(ctx, session.Read{SessionID: v.ID})
			d, ok := data.(message.Delta)
			want := scenario == "timeout" || scenario == "replayed"
			if err != nil || !ok || !d.Final || d.ApprovalExpired != want || d.State != last.State || !d.Valid() {
				t.Fatal("incorrect signal", data, err)
			}
			q := session.Continue{Target: session.Target{SessionID: v.ID, TurnID: last.TID}}
			if !want {
				if b.Continue(ctx, q) == nil {
					t.Fatal("unexpected continuation")
				}
				return
			}
			done := make(chan error, 1)
			go func() { done <- b.Continue(ctx, q) }()
			// The tool callback is finished. A terminal Mod heartbeat no longer
			// reports the request as a live pending call.
			v.PendingCall, v.Review = "", nil
			cmd := takeCommand(t, b, v)
			if cmd.Op != "continue" || cmd.TID != last.TID {
				t.Fatal("wrong continuation")
			}
			v.Key, v.OK = cmd.Key, true
			b.mu.Lock()
			b.handle("/ack", v)
			b.handle("/end", v)
			b.mu.Unlock()
			if <-done != nil || b.Continue(ctx, q) == nil {
				t.Fatal("repeated continuation")
			}
		})
	}
}
