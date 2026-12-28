package daemon

import (
	"testing"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

func TestDesktopPromptIsNotAnApproval(t *testing.T) {
	for _, name := range []string{"cc", "agy", "codex"} {
		for _, enabled := range []bool{false, true} {
			h := &expiryRuntime{}
			if enabled {
				h.caps = []string{"approval.desktop-prompt"}
			}
			reg := agents.Registry{expiryAdapter{name: name, runtime: h}}
			for _, turn := range []string{"t", "idle"} {
				for _, final := range []bool{false, true} {
					d := message.Delta{SessionID: "s", TurnID: turn, State: "running", Final: final, DesktopApprovalPending: true}
					if final {
						d.State = "completed"
					}
					if d.Valid() != (turn != "idle" && !final) {
						t.Fatal("invalid desktop prompt accepted")
					}
					h.next = &d
					for _, opt := range []bool{true, false, true} {
						r := session.Read{SessionID: "s", Step: -1, IncludeDesktopApproval: opt}
						p := deviceReply(t.Context(), nil, repo.Link{}, hostRequest{ID: "read", Agent: name, Body: &r}, reg)
						result, ok := p.(message.Delta)
						want := name == "cc" && enabled && opt && turn != "idle" && !final
						if !ok || result.DesktopApprovalPending != want || !result.Valid() || !d.DesktopApprovalPending {
							t.Fatalf("bad status: %s %t %t %v", name, enabled, opt, p)
						}
					}
					if _, ok := stopTarget(t.Context(), h, "s"); ok {
						t.Fatal("list stop selected a pending prompt")
					}
				}
			}
		}
	}
}
