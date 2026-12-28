//go:build darwin

package cc

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// No socket, process or desktop. Only the project fixture and production
// state files live in the temporary directory. All PIDs are synthetic.
type nativeFixture struct {
	t       *testing.T
	b       *bridge
	mod     event
	request nativeHookNote
}

func newNativeFixture(t *testing.T, tool string) *nativeFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, root := filepath.Join(base, "state"), filepath.Join(base, "project")
	for _, path := range []string{dir, root} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	p := project{ID: uuid.NewString(), Path: root, Installed: true}
	cfg := settings{Socket: filepath.Join(dir, "fixture.sock"), UserPlugin: true, Projects: []project{p}}
	sid, tid, call := uuid.NewString(), uuid.NewString(), "toolu_synthetic_1"
	me := session.Info{ID: chatID, Project: p.ID, Title: "Synthetic chat"}
	mod := event{ID: me.ID, SID: sid, Project: p.ID, Self: &me, Mode: modeSample("default", 1), peerPID: 42,
		Call: call, TID: tid, Turn: &turn{TID: tid, State: "running"}}
	n := nativeHookNote{SID: sid, Path: root, Parent: 42, Tool: tool, Phase: "request", Prompt: uuid.NewString(), Nonce: uuid.NewString()}
	switch tool {
	case "Write":
		cfg.WriteRoot = root
		n.File, n.Content = filepath.Join(root, "sample.txt"), "test"
		mod.Path = n.File
	case "Edit":
		cfg.EditRoot = root
		st, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		cfg.EditIdentity = fileID(st)
		n.File, n.Old, n.Content = filepath.Join(root, "sample.go"), "X = 1", "X = 2"
		if err := os.WriteFile(n.File, []byte("package sample\nconst X = 1\n"), 0600); err != nil {
			t.Fatal(err)
		}
		mod.Path, mod.Old, mod.Edit = n.File, n.Old, true
	case "Bash":
		cfg.CommandRoot = root
		mod.Path, mod.Command = root, true
		n.Content = "echo synthetic"
	default:
		t.Fatal("unrecognized fixture tool")
	}
	mod.Content = n.Content
	if err := save(filepath.Join(dir, "enabled"), cfg); err != nil {
		t.Fatal(err)
	}
	f := &nativeFixture{t: t, mod: mod, request: n}
	f.bind(cfg)
	return f
}

func (f *nativeFixture) bind(cfg settings) {
	f.t.Helper()
	f.b = &bridge{cfg: cfg, engines: make(map[string]*engine), index: make(map[string]session.Info)}
	out, ok := f.b.dispatch("/poll", f.mod).(map[string]any)
	if !ok || out["nativeReviews"] != true {
		f.t.Fatal("no native offer")
	}
	if f.b.dispatch("/turn", f.mod) == nil {
		f.t.Fatal("turn not bound")
	}
}

func (f *nativeFixture) hook(phase string) {
	f.t.Helper()
	n := f.request
	n.Phase, n.Call, n.Nonce, n.Token, n.Received = phase, f.mod.Call, "", "", ""
	if reply := f.b.nativeReviewStep(f.t.Context(), n, 44); len(reply) > 0 {
		f.t.Fatal("unexpected non-request reply")
	}
}

func (f *nativeFixture) stage() {
	f.t.Helper()
	f.hook("pre")
	if f.b.dispatch("/native-stage", f.mod) == nil {
		f.t.Fatal("Mod stage missing")
	}
	f.mod.NativePending, f.mod.PendingCall = true, f.mod.Call
	if f.b.dispatch("/poll", f.mod) == nil {
		f.t.Fatal("no waiting heartbeat")
	}
}

func (f *nativeFixture) exchange(want string) {
	f.t.Helper()
	got := f.b.nativeReviewStep(f.t.Context(), f.request, 43)
	if got["choice"] != want || got["nonce"] != f.request.Nonce || !pendingToken.MatchString(got["token"]) ||
		f.request.Token != "" && f.request.Token != got["token"] {
		f.t.Fatalf("expected %s with the original reference, got %q", want, got["choice"])
	}
	f.request.Token = got["token"]
}

func (f *nativeFixture) read() approval.Request {
	f.t.Helper()
	msg, err := f.b.Read(f.t.Context(), session.Read{SessionID: f.mod.ID})
	card, ok := msg.(approval.Request)
	if err != nil || !ok || !card.Valid() || !card.HostManaged || card.TurnID != f.mod.TID ||
		card.CallID != f.mod.Call || card.SessionID != f.mod.ID {
		f.t.Fatalf("expected live native request, got %T (%v)", msg, err)
	}
	return card
}

func (f *nativeFixture) noCard() {
	f.t.Helper()
	msg, _ := f.b.Read(f.t.Context(), session.Read{SessionID: f.mod.ID})
	if _, ok := msg.(approval.Request); ok {
		f.t.Fatal("unexpected live card")
	}
}

func (f *nativeFixture) pending() approval.Request {
	f.t.Helper()
	f.stage()
	f.exchange("wait")
	f.noCard() // The hook must echo the marker before any phone may act.
	f.exchange("wait")
	return f.read()
}

func (f *nativeFixture) restart() {
	f.b.stopped = true
	f.b.engines[f.mod.ID].clear()
	// Advance only the virtual clock past the old connection's lease.
	time.Sleep(70 * time.Second)
	f.bind(f.b.cfg)
}

func (f *nativeFixture) phone(card approval.Request, choice string) <-chan error {
	b, ctx := f.b, f.t.Context()
	result := make(chan error, 1)
	go func() { result <- b.Decide(ctx, approval.Decision{Ref: card.Ref, Choice: choice}) }()
	synctest.Wait()
	return result
}

func TestCCNativeReviewPhoneReceipt(t *testing.T) {
	for _, tool := range []string{"Write", "Edit", "Bash"} {
		t.Run(tool, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, tool)
				card := f.pending()
				choice := "deny"
				if tool == "Write" {
					choice = "once"
				}
				ack := f.phone(card, choice)
				f.exchange(choice)
				select {
				case <-ack:
					t.Fatal("phone acknowledged before original callback receipt")
				default:
				}
				f.request.Received = choice
				f.exchange("received")
				if err := <-ack; err != nil {
					t.Fatal(err)
				}
				f.noCard()
				if reply := f.b.nativeReviewStep(t.Context(), f.request, 43); len(reply) != 0 {
					t.Fatal("duplicate receipt accepted")
				}
				if err := <-f.phone(card, "deny"); !errors.Is(err, agents.ErrApprovalUnavailable) {
					t.Fatal("repeat decision", err)
				}
			})
		})
	}
}

// The Mod can stage a candidate while the engine is still checking the
// tool. A host allow, denial, or cancellation may then complete the call
// without ever issuing PermissionRequest. Neither a heartbeat nor the
// presence of matching PreToolUse evidence can manufacture a phone card.
func TestCCNativeStageNeedsPermissionRequest(t *testing.T) {
	for _, tool := range []string{"Read", "Write", "Edit", "Bash", "Outside", "WebFetch"} {
		for _, evidence := range []string{"stage-only", "with-pre"} {
			t.Run(tool+"/"+evidence, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := nativeScopeFixture(t, tool)
					if evidence == "with-pre" {
						f.request.Offer = ""
						f.hook("pre")
					}
					if got, ok := f.b.dispatch("/native-stage", f.mod).(map[string]bool); !ok || !got["staged"] {
						t.Fatal("fixture did not stage a matching call")
					}
					f.mod.NativePending, f.mod.PendingCall = true, f.mod.Call
					check := func() {
						t.Helper()
						if f.b.dispatch("/poll", f.mod) == nil {
							t.Fatal("no live heartbeat")
						}
						e := f.b.engines[f.mod.ID]
						if e.native.pending != f.mod.Call || e.ask != nil {
							t.Fatal("pending Mod call created an approval without a native request")
						}
						msg, err := f.b.Read(t.Context(), session.Read{SessionID: f.mod.ID, IncludeApprovalScopes: true, IncludeDesktopApproval: true})
						d, ok := msg.(message.Delta)
						if err != nil || !ok || d.TurnID != f.mod.TID || d.State != "running" || d.DesktopApprovalPending {
							t.Fatalf("unexpected phone state without PermissionRequest: %T %v", msg, err)
						}
						markers, err := filepath.Glob(filepath.Join(filepath.Dir(f.b.cfg.Socket), pendingPrefix+"*"))
						if err != nil || len(markers) != 0 {
							t.Fatal("created a recoverable approval before the native request")
						}
					}
					for range 3 {
						check()
						time.Sleep(250 * time.Millisecond)
					}
					f.restart()
					check()
					if f.b.dispatch("/native-close", f.mod) == nil {
						t.Fatal("failed to retire unconfirmed call")
					}
					f.noCard()
				})
			})
		}
	}
}

func TestCCNativeReviewRebind(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Write")
		old := f.pending()
		f.restart()
		f.noCard()
		f.exchange("wait")
		fresh := f.read()
		if old.InstanceID == fresh.InstanceID || old.ApprovalID == fresh.ApprovalID || !sameReviewDetails(old, fresh) {
			t.Fatal("same live invocation must receive fresh phone references")
		}
		if err := <-f.phone(old, "once"); !errors.Is(err, agents.ErrApprovalUnavailable) {
			t.Fatal("stale card accepted", err)
		}
		if f.read().Ref != fresh.Ref {
			t.Fatal("stale decision disturbed fresh reference")
		}
		result := f.phone(fresh, "deny")
		f.exchange("deny")
		f.request.Received = "deny"
		f.exchange("received")
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		f.noCard()
	})
}

func TestCCNativeReviewLostReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Edit")
		card := f.pending()
		ack := f.phone(card, "once")
		f.exchange("once")
		if err := <-ack; err == nil {
			t.Fatal("lost receipt counted as success")
		}
		f.request.Received = "once"
		if reply := f.b.nativeReviewStep(t.Context(), f.request, 43); len(reply) != 0 {
			t.Fatal("late receipt accepted")
		}
		f.restart()
		f.request.Received = ""
		if reply := f.b.nativeReviewStep(t.Context(), f.request, 43); len(reply) != 0 {
			t.Fatal("lost receipt was replayed")
		}
		f.noCard()
	})
}

func TestCCNativeReviewRetire(t *testing.T) {
	for _, reason := range []string{"post", "failure", "mod-close", "heartbeat", "new-engine", "delayed-idle", "mode", "turn"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Bash")
				old := f.pending()
				mod := f.mod
				switch reason {
				case "post", "failure":
					f.hook(reason)
				case "mod-close":
					if f.b.dispatch("/native-close", mod) == nil {
						t.Fatal("missing close")
					}
				case "heartbeat":
					mod.NativePending = false
					mod.PendingCall = ""
					f.b.dispatch("/poll", mod)
				case "mode":
					mod.Mode = modeSample("plan", 2)
					f.b.dispatch("/poll", mod)
				case "turn":
					mod.Turn = &turn{TID: mod.TID, State: "completed"}
					f.b.dispatch("/end", mod)
				case "new-engine", "delayed-idle":
					mod.peerPID++
					mod.Turn = nil
					mod.NativePending, mod.PendingCall = false, ""
					if reason == "delayed-idle" {
						f.b.dispatch("/poll", mod)
						f.noCard()
					}
					mod.NativeIdle = true
					f.b.dispatch("/poll", mod)
					msg, err := f.b.Read(t.Context(), session.Read{SessionID: mod.ID})
					d, ok := msg.(message.Delta)
					if err != nil || !ok || d.State == "running" || d.State == "cancelled" || d.ApprovalExpired {
						t.Fatal("stale running turn or false abort after fresh idle heartbeat")
					}
				}
				f.noCard()
				if err := <-f.phone(old, "once"); err == nil {
					t.Fatal("retired card accepted")
				}
				reply := f.b.nativeReviewStep(t.Context(), f.request, 43)
				if reply["choice"] != "" && reply["choice"] != "retry" {
					t.Fatal("retired callback still actionable")
				}
				f.noCard()
			})
		})
	}
}

func TestCCNativeReviewRequiresNativeAndModAgreement(t *testing.T) {
	for _, gap := range []string{"pre", "stage", "heartbeat", "project", "mode", "root", "call", "input", "prompt", "parent", "no-installation"} {
		t.Run(gap, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Write")
				if gap != "pre" {
					f.hook("pre")
				}
				stage := f.mod
				if gap == "project" {
					stage.Project = "another-project"
				}
				if gap != "stage" {
					f.b.dispatch("/native-stage", stage)
				}
				f.mod.NativePending, f.mod.PendingCall = true, f.mod.Call
				switch gap {
				case "mode":
					f.mod.Mode = modeSample("auto", 2)
				case "root":
					f.request.Path = filepath.Dir(f.request.Path)
				case "call":
					f.request.Call = "toolu_synthetic_2"
				case "input":
					f.request.Content += " changed"
				case "prompt":
					f.request.Prompt = uuid.NewString()
				case "parent":
					f.request.Parent = 46
				case "no-installation":
					if err := os.Remove(filepath.Join(filepath.Dir(f.b.cfg.Socket), "enabled")); err != nil {
						t.Fatal(err)
					}
				}
				if gap != "heartbeat" {
					f.b.dispatch("/poll", f.mod)
				}
				if got := f.b.nativeReviewStep(t.Context(), f.request, 43); len(got) != 0 {
					t.Fatal("unmatched request paired with a live turn")
				}
				f.noCard()
			})
		})
	}
}

func TestCCNativeReviewSameArgs(t *testing.T) {
	for _, timing := range []string{"overlap", "later", "after-restart"} {
		t.Run(timing, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Bash")
				old := f.pending()
				if timing == "after-restart" {
					f.restart()
					f.exchange("wait")
					old = f.read()
				}
				if timing != "overlap" {
					f.hook("post")
				}
				// The second PermissionRequest is identical to a late copy of
				// the first. Only pre and the Mod carry their distinct call IDs.
				f.mod.Call = "toolu_synthetic_2"
				f.mod.PendingCall = f.mod.Call
				f.hook("pre")
				f.b.dispatch("/native-stage", f.mod)
				f.b.dispatch("/poll", f.mod)
				f.request.Token, f.request.Nonce = "", uuid.NewString()
				if reply := f.b.nativeReviewStep(t.Context(), f.request, 45); len(reply) != 0 {
					t.Fatal("ambiguous identical input was admitted")
				}
				f.noCard()
				if err := <-f.phone(old, "once"); err == nil {
					t.Fatal("old decision was accepted")
				}
			})
		})
	}
}

func TestCCNativeReviewReconnectBoundary(t *testing.T) {
	for _, changed := range []string{"hook-pid", "engine-pid", "turn", "call", "file", "nonce"} {
		t.Run(changed, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Write")
				f.pending()
				peer := 43
				switch changed {
				case "hook-pid":
					peer = 58
				case "engine-pid":
					f.mod.peerPID, f.request.Parent = 55, 55
				case "turn":
					f.mod.TID = uuid.NewString()
					f.mod.Turn.TID = f.mod.TID
				case "call":
					f.mod.PendingCall = "toolu_synthetic_3"
				case "file":
					if err := os.WriteFile(f.request.File, []byte("changed"), 0600); err != nil {
						t.Fatal(err)
					}
				case "nonce":
					f.request.Nonce = uuid.NewString()
				}
				f.restart()
				if reply := f.b.nativeReviewStep(t.Context(), f.request, peer); len(reply) != 0 {
					t.Fatal("unrelated callback restored the old approval")
				}
				f.noCard()
			})
		})
	}
}

func TestCCNativeReviewWaitingForModHeartbeat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Write")
		old := f.pending()
		f.mod.NativePending, f.mod.PendingCall = false, ""
		f.restart()
		f.exchange("retry")
		f.noCard()
		f.mod.NativePending, f.mod.PendingCall = true, f.mod.Call
		f.b.dispatch("/poll", f.mod)
		f.exchange("wait")
		if f.read().Ref == old.Ref {
			t.Fatal("old phone reference reused")
		}
	})
}

func TestCCNativeReviewTwoPhones(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Write")
		card := f.pending()
		start := make(chan struct{})
		result := make(chan error, 2)
		for _, choice := range []string{"once", "deny"} {
			go func() {
				<-start
				result <- f.b.Decide(t.Context(), approval.Decision{Ref: card.Ref, Choice: choice})
			}()
		}
		close(start)
		synctest.Wait()
		first := <-result
		if !errors.Is(first, agents.ErrApprovalUnavailable) {
			t.Fatal("competing decision failed to retire", first)
		}
		reply := f.b.nativeReviewStep(t.Context(), f.request, 43)
		if reply["choice"] != "once" && reply["choice"] != "deny" {
			t.Fatal("missing single decision")
		}
		f.request.Received = reply["choice"]
		f.exchange("received")
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		f.noCard()
	})
}

func TestCCNativeReviewDesktopAnswerDuringWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Edit")
		card := f.pending()
		response := make(chan map[string]string, 1)
		go func() { response <- f.b.nativeReviewStep(t.Context(), f.request, 43) }()
		synctest.Wait()
		f.hook("post")
		if reply := <-response; len(reply) != 0 {
			t.Fatal("callback returned a decision after the desktop answered")
		}
		f.noCard()
		if err := <-f.phone(card, "deny"); err == nil {
			t.Fatal("stale decline accepted")
		}
	})
}

func TestNativeCompoundCommandKeepsOnlyTheExactRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newNativeFixture(t, "Bash")
		const line = "echo 'two words' && echo 中文 | cat"
		f.mod.Content, f.request.Content = line, line
		card := f.pending()
		if card.Details == nil || card.Details.Content != line || card.Details.AllowSession || card.Details.PersistentRule != "" {
			t.Fatal(card.Details)
		}
		for _, offer := range []string{"session", "localSettings"} {
			proposal := nativeProposal{Scope: hookScope{Tool: "Bash"}, Offer: offer}
			if tool, _ := proposal.rule(f.mod.Path, line); tool != "" {
				t.Fatal("a compound line was turned into a rule")
			}
		}
		ack := f.phone(card, "once")
		f.exchange("once")
		f.request.Received = "once"
		f.exchange("received")
		if err := <-ack; err != nil {
			t.Fatal(err)
		}
		f.noCard()
	})
}
