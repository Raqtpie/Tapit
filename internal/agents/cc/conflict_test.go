//go:build !windows

package cc

import (
	"errors"
	"path/filepath"
	"testing"

	"tapit/internal/agents"
	"tapit/protocol/approval"
	"tapit/protocol/message"
)

func TestCompetingPhoneWithLiveEngine(t *testing.T) {
	_, b, v := isolated(t)
	v.Turn = &turn{TID: "t", State: "running"}
	b.handle("/turn", v)
	if err := b.Send(t.Context(), message.Send{SessionID: v.ID, Text: "another device"}); !errors.Is(err, agents.ErrTurnBusy) {
		t.Fatal(err)
	}
	v.TID = "t"
	v.Path = filepath.Join(b.cfg.WriteRoot, "lab.txt")
	v.Content = "test"
	v.Call = "test"
	v.HostManaged = true
	a := b.challenge(v)
	if a == nil {
		t.Fatal("missing approval")
	}
	ready := make(chan struct{})
	res := make(chan error, 2)
	for _, v := range []string{"once", "deny"} {
		go func() { <-ready; res <- b.Decide(t.Context(), approval.Decision{Ref: a.req.Ref, Choice: v}) }()
	}
	close(ready)
	x, y := <-res, <-res
	if x == nil {
		x, y = y, x
	}
	if !errors.Is(x, agents.ErrApprovalUnavailable) || y != nil {
		t.Fatal(x, y)
	}
}
