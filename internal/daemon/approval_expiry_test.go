package daemon

import (
	"bytes"
	"context"
	"slices"
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type expiryAdapter struct {
	agents.Adapter
	name    string
	runtime *expiryRuntime
}

func (a expiryAdapter) Name() string                                 { return a.name }
func (a expiryAdapter) Open(context.Context) (agents.Runtime, error) { return a.runtime, nil }

type expiryRuntime struct {
	agents.Runtime
	caps []string
	next protocol.Payload
}

func (r *expiryRuntime) Capabilities() []string { return r.caps }
func (r *expiryRuntime) Close() error           { return nil }
func (r *expiryRuntime) Read(_ context.Context, _ session.Read) (protocol.Payload, error) {
	return r.next, nil
}

func TestApprovalExpiryNegotiatedForCCCompletedTurnsOnly(t *testing.T) {
	all := []string{"session.read", "session.continue"}
	for _, row := range []struct {
		name  string
		caps  []string
		offer bool
	}{
		{"cc", all, true}, {"cc", all[:1], false}, {"cc", all[1:], false}, {"codex", all, false}, {"agy", all, false},
	} {
		host := &expiryRuntime{caps: row.caps}
		reg := agents.Registry{expiryAdapter{name: row.name, runtime: host}}
		caps := snapshot(t.Context(), reg).Agents[0].Capabilities
		if slices.Contains(caps, "approval.expiry") != row.offer ||
			slices.Contains(caps, "session.continuation-state") != row.offer {
			t.Fatal("wrong capabilities", row, caps)
		}
		for _, opt := range []bool{false, true, false} {
			for _, state := range []string{"running", "failed", "cancelled", "completed", "idle", "ordinary"} {
				original := message.Delta{SessionID: "s", TurnID: "t", State: state, Text: "test", Final: state != "running", ApprovalExpired: state != "ordinary"}
				if state == "idle" {
					original.TurnID = "idle"
					original.State = "completed"
				}
				if state == "ordinary" {
					original.State = "completed"
				}
				want := opt && row.offer && state == "completed"
				for _, pointer := range []bool{true, false} {
					saved := original
					if pointer {
						host.next = &saved
					} else {
						host.next = saved
					}
					caps := []string{"session.read", "session.continue"}
					if opt {
						caps = append(caps, "approval.expiry")
					}
					req := negotiatedRequest(t, "read", row.name, protocol.SessionRead{SessionID: "s", Step: -1}, caps...)
					result := deviceReply(t.Context(), nil, repo.Link{}, req, reg)
					v, raw := negotiatedReadResult(t, *req.Body.(*session.Read), result)
					if bytes.Contains(raw, []byte("approval_expired")) != want {
						t.Fatalf("bad expiry=%v %s %s %s", want, row.name, state, raw)
					}
					got, ok := v.(*message.Delta)
					if !ok || got.ApprovalExpired != want || saved != original {
						t.Fatal("incorrect projection or mutated native result")
					}
				}
			}
		}
	}
}

func TestContinuationBlockedNeedsOwnOptIn(t *testing.T) {
	for _, name := range []string{"cc", "agy", "codex"} {
		h := &expiryRuntime{caps: []string{"session.read", "session.continue"}}
		reg := agents.Registry{expiryAdapter{name: name, runtime: h}}
		for _, state := range []string{"cancelled", "running", "completed", "failed"} {
			d := message.Delta{SessionID: "s", TurnID: "t", State: state, Final: state != "running", ContinuationBlocked: true}
			h.next = &d
			for _, opt := range []bool{false, true, false} {
				caps := []string{"session.read", "session.continue"}
				if opt {
					caps = append(caps, "session.continuation-state")
				} else {
					caps = append(caps, "approval.expiry")
				}
				frame := negotiatedRequest(t, "q", name, protocol.SessionRead{SessionID: "s"}, caps...)
				res := deviceReply(t.Context(), nil, repo.Link{}, frame, reg)
				_, buf := negotiatedReadResult(t, *frame.Body.(*session.Read), res)
				want := opt && name == "cc" && state == "cancelled"
				if bytes.Contains(buf, []byte("continuation_blocked")) != want || !d.ContinuationBlocked {
					t.Fatalf("wrong projection for %s, %s, %t: %s", name, state, opt, buf)
				}
			}
		}
	}
}
