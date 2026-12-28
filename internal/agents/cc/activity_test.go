//go:build !windows

package cc

import (
	"tapit/protocol/approval"
	"tapit/protocol/session"
	"testing"
	"time"
)

func TestSummaryDoesNotWakeCC(t *testing.T) {
	_, b, v := isolated(t)
	e := b.engines[v.ID]
	e.current = turn{TID: "a", State: "running"}
	check := func(want session.Activity) {
		t.Helper()
		page, err := b.List(t.Context(), session.List{Agent: "cc", IncludeActivity: true})
		if err != nil || len(page.Sessions) != 1 || page.Sessions[0].Activity != want {
			t.Fatal("wrong summary", want, err, page)
		}
	}
	check(session.Running)
	e.ask = &challenge{req: approval.Request{Ref: approval.Ref{TurnID: "a"}, HostManaged: true,
		Details: &approval.Details{Operation: "create", TargetKind: "file", Target: "test.txt", Negative: "decline"}}, done: make(chan struct{})}
	e.ask.renew()
	check(session.Pending)
	e.ask.lease = time.Now().Add(-time.Second)
	check(session.Running)
	e.seen = time.Now().Add(-time.Minute)
	check(session.Unknown)
	if e.job != nil || len(b.opening) > 0 {
		t.Fatal("status query touched Desktop")
	}
}
