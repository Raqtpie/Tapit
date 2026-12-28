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
)

// Keep the same callback, state directory and daemon. Only the Mod's
// heartbeat stops. The real hook sleeps one second between retry replies.
func nativeHeartbeatGap(t *testing.T, gap time.Duration) (*nativeFixture, approval.Request) {
	t.Helper()
	f := newNativeFixture(t, "Write")
	old := f.pending()
	f.b.dispatch("/poll", f.mod)
	until := time.Now().Add(gap)
	for range 3 {
		f.exchange("wait")
	}
	for time.Now().Before(until) {
		f.exchange("retry")
		time.Sleep(time.Second)
	}
	f.noCard()
	if err := <-f.phone(old, "deny"); err == nil {
		t.Fatal("accepted a decision without a current engine heartbeat")
	}
	return f, old
}

func TestCCNativeHeartbeatReconnect(t *testing.T) {
	for _, gap := range []time.Duration{6 * time.Second, 75 * time.Second} {
		t.Run(gap.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, old := nativeHeartbeatGap(t, gap)
				f.b.dispatch("/poll", f.mod)
				f.noCard()
				if err := <-f.phone(old, "once"); !errors.Is(err, agents.ErrApprovalUnavailable) {
					t.Fatal("a heartbeat alone enabled the old card", err)
				}
				// A different Hook process has no authority to renew this call.
				if reply := f.b.nativeReviewStep(t.Context(), f.request, 55); len(reply) != 0 {
					t.Fatal("different hook PID recovered the call")
				}
				f.noCard()
				f.exchange("wait")
				fresh := f.read()
				if fresh.InstanceID == old.InstanceID || fresh.ApprovalID == old.ApprovalID || !sameReviewDetails(fresh, old) {
					t.Fatal("reference not rotated for the same operation")
				}
				if err := <-f.phone(old, "deny"); !errors.Is(err, agents.ErrApprovalUnavailable) {
					t.Fatal("stale card affected the new request", err)
				}
				choice := "deny"
				if gap == 6*time.Second {
					choice = "once"
				}
				ack := f.phone(fresh, choice)
				f.exchange(choice)
				f.request.Received = choice
				f.exchange("received")
				if err := <-ack; err != nil {
					t.Fatal(err)
				}
				f.noCard()
			})
		})
	}
}

func TestCCNativeHeartbeatMustStillMatch(t *testing.T) {
	for _, changed := range []string{"engine", "call", "turn", "mode", "revision", "no-mode", "no-wait", "file", "marker", "stale-poll", "desktop-first"} {
		t.Run(changed, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, old := nativeHeartbeatGap(t, 75*time.Second)
				mod := f.mod
				switch changed {
				case "engine":
					mod.peerPID++
				case "call":
					mod.PendingCall = "toolu_new"
				case "turn":
					mod.Turn = &turn{TID: uuid.NewString(), State: "running"}
				case "mode":
					mod.Mode = modeSample("plan", 2)
				case "revision":
					mod.Mode = modeSample("default", 3)
				case "no-mode":
					mod.Mode = nil
				case "no-wait":
					mod.PendingCall, mod.NativePending = "", false
				case "desktop-first":
					f.hook("post")
				case "file":
					if err := os.WriteFile(f.request.File, []byte("different"), 0600); err != nil {
						t.Fatal(err)
					}
				case "marker":
					path := f.b.pendingPath(f.request.Token)
					if err := os.Rename(path, filepath.Join(filepath.Dir(path), "old")); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				f.b.dispatch("/poll", mod)
				if changed == "stale-poll" {
					time.Sleep(modeTTL + time.Millisecond)
				}
				f.noCard()
				if reply := f.b.nativeReviewStep(t.Context(), f.request, 43); reply["choice"] != "" && reply["choice"] != "retry" {
					t.Fatal("reopened a retired or unconfirmed native approval")
				}
				if changed == "marker" {
					// A second delayed callback must still compare against the
					// original marker, even after the first comparison failed.
					if reply := f.b.nativeReviewStep(t.Context(), f.request, 43); reply["choice"] != "" {
						t.Fatal("replacement marker accepted on a second callback")
					}
				}
				f.noCard()
				if err := <-f.phone(old, "once"); err == nil {
					t.Fatal("accepted stale phone decision")
				}
			})
		})
	}
}

func TestCCNativeHeartbeatOnlyUndecided(t *testing.T) {
	for _, state := range []string{"unarmed", "consumed", "lost", "expired-hook"} {
		t.Run(state, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newNativeFixture(t, "Bash")
				if state == "unarmed" {
					f.stage()
					f.exchange("wait")
				} else {
					card := f.pending()
					if state == "expired-hook" {
						// The callback ceased to be live while the Mod was still online.
						for range 5 {
							time.Sleep(2 * time.Second)
							f.b.dispatch("/poll", f.mod)
						}
					} else {
						ack := f.phone(card, "deny")
						f.exchange("deny")
						if state == "consumed" {
							f.request.Received = "deny"
							f.exchange("received")
							f.request.Received = ""
						}
						if err := <-ack; (err == nil) != (state == "consumed") {
							t.Fatal("unexpected acknowledgement", err)
						}
					}
				}
				time.Sleep(75 * time.Second)
				f.b.dispatch("/poll", f.mod)
				if reply := f.b.nativeReviewStep(t.Context(), f.request, 43); len(reply) != 0 {
					t.Fatal("invalid call survived the heartbeat gap")
				}
				f.noCard()
			})
		})
	}
}
