//go:build darwin

package cc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"tapit/internal/agents"
)

func nextNativeTool(f *nativeFixture, call string) {
	f.mod.Call = call
	f.mod.NativePending, f.mod.PendingCall = false, ""
	f.request.Token, f.request.Received, f.request.Nonce = "", "", uuid.NewString()
}

// The Mod declines to stage an identical second call, but the external
// PreToolUse hook is still invoked for it. No late request can pair with B.
func TestNativeRepeatThenDistinct(t *testing.T) {
	for _, variant := range []string{"no-stage", "attempted-stage", "restart", "failure", "same-path", "repeated-post"} {
		t.Run(variant, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Write")
				f.pending()
				if variant == "restart" {
					f.restart()
					f.exchange("wait")
					f.read()
				}
				f.hook("post")
				f.noCard()
				nextNativeTool(f, "toolu_again")
				f.hook("pre")
				if variant == "attempted-stage" && f.b.dispatch("/native-stage", f.mod) != nil {
					t.Fatal("duplicate was staged")
				}
				if variant == "failure" {
					f.hook("failure")
				}
				if variant == "repeated-post" {
					f.hook("post")
				}
				old := f.request
				f.noCard()
				nextNativeTool(f, "toolu_distinct")
				if variant == "same-path" {
					f.mod.Content = "different"
					f.request.Content = f.mod.Content
				} else {
					f.mod.Path = filepath.Join(f.request.Path, "other.txt")
					f.request.File = f.mod.Path
				}
				f.stage()
				if len(f.b.nativeReviewStep(t.Context(), old, 48)) != 0 {
					t.Fatal("late A callback matched B")
				}
				f.noCard()
				f.exchange("wait")
				f.exchange("wait")
				card := f.read()
				ack := f.phone(card, "deny")
				f.exchange("deny")
				f.request.Received = "deny"
				f.exchange("received")
				if err := <-ack; err != nil {
					t.Fatal(err)
				}
				f.noCard()
			})
		})
	}
}

func delayedNativeCompletion(f *nativeFixture, phase string) nativeHookNote {
	n := f.request
	n.Call, n.Phase, n.Nonce, n.Token, n.Received = f.mod.Call, phase, "", "", ""
	return n
}

// Another turn may reuse a provider tool ID in the same process. A stale
// result still has the old prompt and/or input and cannot retire a new card.
func TestNativeLateResultAfterIDReuse(t *testing.T) {
	for _, when := range []string{"active", "gap", "recovered", "expired"} {
		t.Run(when, func(t *testing.T) {
			for _, diff := range []string{"path", "content", "prompt", "prompt-missing", "prompt-added"} {
				t.Run(diff, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						f := newNativeFixture(t, "Write")
						if diff == "prompt-added" {
							f.request.Prompt = ""
						}
						f.pending()
						old := delayedNativeCompletion(f, "post")
						f.hook("post")
						end := f.mod
						end.Turn = &turn{TID: end.TID, State: "completed"}
						if f.b.dispatch("/end", end) == nil {
							t.Fatal("did not finish turn")
						}
						nextNativeTool(f, f.mod.Call)
						f.mod.TID = uuid.NewString()
						f.mod.Turn = &turn{TID: f.mod.TID, State: "running"}
						if f.b.dispatch("/turn", f.mod) == nil {
							t.Fatal("did not start next turn")
						}
						switch diff {
						case "path":
							f.mod.Path = filepath.Join(f.request.Path, "different.txt")
							f.request.File = f.mod.Path
						case "content":
							f.mod.Content = "other"
							f.request.Content = f.mod.Content
						case "prompt", "prompt-added":
							f.request.Prompt = uuid.NewString()
						case "prompt-missing":
							f.request.Prompt = ""
						}
						live := f.pending()
						if when == "gap" || when == "recovered" {
							f.restart()
							if when == "recovered" {
								f.exchange("wait")
								live = f.read()
							}
						}
						if when == "expired" {
							time.Sleep(engineTTL + time.Millisecond)
						}
						for _, phase := range []string{"post", "failure"} {
							old.Phase = phase
							f.b.nativeReviewStep(t.Context(), old, 46)
						}
						if when == "gap" {
							f.exchange("wait")
							live = f.read()
						}
						if when == "expired" {
							f.noCard()
							f.b.dispatch("/poll", f.mod)
							f.exchange("wait")
							live = f.read()
						}
						if f.read().Ref != live.Ref {
							t.Fatal("late event changed the current reference")
						}
						f.hook("failure")
						f.noCard()
						if err := <-f.phone(live, "deny"); !errors.Is(err, agents.ErrApprovalUnavailable) {
							t.Fatal("current result did not retire its own card", err)
						}
					})
				})
			}
		})
	}
}

func TestNativeCompletionWhenUnavailable(t *testing.T) {
	for _, when := range []string{"expired", "gap", "restored-expired"} {
		t.Run(when, func(t *testing.T) {
			for _, phase := range []string{"post", "failure", "close"} {
				t.Run(phase, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						f := newNativeFixture(t, "Bash")
						f.pending()
						if when != "expired" {
							f.restart()
							if when == "restored-expired" {
								f.exchange("wait")
								f.read()
							}
						}
						if when != "gap" {
							time.Sleep(engineTTL + time.Millisecond)
						}
						e := f.b.engines[f.mod.ID]
						seen := e.seen
						if phase == "close" {
							f.b.dispatch("/native-close", f.mod)
						} else {
							f.hook(phase)
						}
						if !e.seen.Equal(seen) {
							t.Fatal("completion refreshed heartbeat")
						}
						f.noCard()
						f.b.dispatch("/poll", f.mod)
						if got := f.b.nativeReviewStep(t.Context(), f.request, 43); len(got) != 0 {
							t.Fatalf("answered call recovered under stale heartbeat: %s", got["choice"])
						}
						f.noCard()
						if _, err := os.Lstat(f.b.pendingPath(f.request.Token)); !os.IsNotExist(err) {
							t.Fatal("answered call retained a pending marker", err)
						}
					})
				})
			}
		})
	}
}

func TestNativeRecoveredEvidenceMustAgree(t *testing.T) {
	for _, caseName := range []string{"pre-prompt", "pre-input", "pre-call", "stage-input", "stage-call"} {
		t.Run(caseName, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Write")
				f.pending()
				f.restart()
				// An old preflight or stage may arrive first on the fresh
				// socket. Conflicting observations must never authenticate
				// the original hook or become its completion witness.
				pre := delayedNativeCompletion(f, "pre")
				mod := f.mod
				switch caseName {
				case "pre-prompt":
					pre.Prompt = uuid.NewString()
				case "pre-input":
					pre.Content += " changed"
				case "pre-call":
					pre.Call = "toolu_other"
				case "stage-input":
					mod.Content += " changed"
				case "stage-call":
					mod.Call = "toolu_other"
				}
				if strings.HasPrefix(caseName, "pre-") {
					f.b.nativeReviewStep(t.Context(), pre, 44)
				} else {
					f.b.dispatch("/native-stage", mod)
				}
				if got := f.b.nativeReviewStep(t.Context(), f.request, 43); len(got) != 0 {
					t.Fatal("conflicting callback restored an actionable request")
				}
				f.noCard()
			})
		})
	}
}

func TestNativeExpiredCompletionRejectsWrongSource(t *testing.T) {
	for _, kind := range []string{"hook-parent", "hook-session", "hook-project", "hook-call", "hook-old", "hook-pre", "mod-pid", "mod-session", "mod-turn", "mod-project", "mod-call"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Edit")
				old := f.pending()
				time.Sleep(engineTTL + time.Millisecond)
				e := f.b.engines[f.mod.ID]
				seen, lease := e.seen, e.ask.lease
				end := delayedNativeCompletion(f, "failure")
				mod := f.mod
				switch kind {
				case "hook-parent":
					end.Parent++
				case "hook-session":
					end.SID = uuid.NewString()
				case "hook-project":
					end.Path = filepath.Dir(end.Path)
				case "hook-call":
					end.Call = "another"
				case "hook-old":
					end.Old += " mistake"
				case "hook-pre":
					end.Phase = "pre"
				case "mod-pid":
					mod.peerPID++
				case "mod-session":
					mod.SID = uuid.NewString()
				case "mod-turn":
					mod.TID = uuid.NewString()
				case "mod-project":
					mod.Project = uuid.NewString()
				case "mod-call":
					mod.Call = "another"
				}
				if strings.HasPrefix(kind, "mod-") {
					f.b.dispatch("/native-close", mod)
				} else {
					f.b.nativeReviewStep(t.Context(), end, 44)
				}
				if !e.seen.Equal(seen) || e.ask == nil || !e.ask.lease.Equal(lease) {
					t.Fatal("unverified completion changed original call")
				}
				f.noCard()
				if err := <-f.phone(old, "deny"); err == nil {
					t.Fatal("expired heartbeat authorized a decision")
				}
				if f.b.dispatch("/native-stage", f.mod) != nil {
					t.Fatal("expired heartbeat accepted a stage")
				}
				f.exchange("retry")
				f.b.dispatch("/poll", f.mod)
				f.exchange("wait")
				if f.read().Ref == old.Ref {
					t.Fatal("heartbeat restored the previous phone reference")
				}
			})
		})
	}
}
