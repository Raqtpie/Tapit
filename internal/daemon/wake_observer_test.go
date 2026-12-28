package daemon

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// All methods other than List, Read and Close are deliberately absent.
type observeAdapter struct {
	agents.Adapter
	name string
	host agents.Runtime
}

func (a observeAdapter) Name() string                                 { return a.name }
func (a observeAdapter) Open(context.Context) (agents.Runtime, error) { return a.host, nil }

type observeHost struct {
	agents.Runtime
	rows    []session.Info
	reply   protocol.Payload
	desktop bool
	reads   []session.Read
	offsets []int
	broken  bool
	closes  int
}

func (h *observeHost) Capabilities() []string {
	caps := []string{"session.list", "session.read", "approval.decision", "approval.scopes"}
	if h.desktop {
		caps = append(caps, "approval.desktop-prompt")
	}
	return caps
}
func (h *observeHost) Close() error { h.closes++; return nil }
func (h *observeHost) List(_ context.Context, q session.List) (session.Snapshot, error) {
	h.offsets = append(h.offsets, q.Offset)
	if q != (session.List{Agent: q.Agent, Offset: q.Offset, IncludeActivity: true, IncludeOrigins: q.Agent == "cc"}) {
		panic("unexpected list options")
	}
	if h.broken && q.Offset != 0 {
		return session.Snapshot{}, errors.New("unavailable page")
	}
	end := min(q.Offset+2, len(h.rows))
	return session.Snapshot{Agent: q.Agent, Sessions: h.rows[q.Offset:end], More: end < len(h.rows)}, nil
}
func (h *observeHost) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	h.reads = append(h.reads, q)
	if h.reply == nil {
		return nil, errors.New("unavailable read")
	}
	return h.reply, nil
}

func observeCard(call string) approval.Request {
	return approval.Request{
		Ref:         approval.Ref{SessionID: "s", TurnID: "turn", ApprovalID: "request", InstanceID: "host", CallID: call},
		HostManaged: true,
		Details:     &approval.Details{Operation: "create", TargetKind: "file", Target: "private.txt", Negative: "decline"},
	}
}

func TestWakeObserverApprovalIdentityAndBaseline(t *testing.T) {
	for _, name := range []string{"cc", "agy", "codex"} {
		t.Run(name, func(t *testing.T) {
			var o wakeObserver
			h := &observeHost{rows: []session.Info{{ID: "s", Activity: session.Pending}}}
			adapters := agents.Registry{observeAdapter{name: name, host: h}}
			check := func(reply protocol.Payload, notify bool) {
				t.Helper()
				h.reply = reply
				got := o.scan(t.Context(), adapters, time.Now())
				if notify && !slices.Equal(got, []wakeEvent{{name, "s", "approval"}}) || !notify && len(got) != 0 {
					t.Fatalf("unexpected wake for %T: %v", reply, got)
				}
			}
			a := observeCard("first")
			check(&a, false)
			check(a, false)
			check(nil, false)
			check(&a, false)
			a.CallID = "another"
			check(&a, true)
			check(&a, false)
			a.ApprovalID = "replacement"
			check(a, true)
			a.SessionID = "elsewhere"
			check(a, false)
			a = observeCard("expired")
			a.HostManaged, a.ExpiresAtMS = false, 1
			check(a, false)
			q := question.Request{Ref: question.Ref{QuestionID: "q", SessionID: "s", TurnID: "turn", CallID: "input", InstanceID: "host"},
				Questions: []question.Question{{ID: "choice", Question: "input", Options: []question.Option{}, AllowCustom: true}}}
			if !q.Valid() {
				t.Fatal("invalid fixture")
			}
			check(&q, false)
			check(observeCard("after-question"), true)
			for _, r := range h.reads {
				if !r.IncludeHostLifetime || !r.IncludeQuestion || !r.IncludeApprovalDetails || !r.IncludeChanges ||
					!r.IncludeApprovalScopes || !r.IncludeSessionChoice || r.IncludeCommandFile != (name == "codex") ||
					r.IncludeNetwork != (name == "codex") || r.Follow || r.SessionID != "s" {
					t.Fatal("wrong read options", r)
				}
			}
		})
	}
}

func TestWakeObserverPagesAndFailureIsolation(t *testing.T) {
	var o wakeObserver
	cc := &observeHost{rows: []session.Info{
		{ID: "idle", Activity: session.Idle}, {ID: "running", Activity: session.Running},
		{ID: "unknown", Activity: session.Unknown}, {ID: "s", Activity: session.Pending},
		{ID: "s", Activity: session.Pending},
	}, broken: true, reply: observeCard("existing")}
	agy := &observeHost{rows: []session.Info{}}
	adapters := agents.Registry{observeAdapter{name: "cc", host: cc}, observeAdapter{name: "agy", host: agy}}
	scan := func(want ...wakeEvent) {
		t.Helper()
		if got := o.scan(t.Context(), adapters, time.Now()); !slices.Equal(got, want) {
			t.Fatal("unexpected events", got)
		}
	}
	scan()
	if len(cc.reads) != 0 {
		t.Fatal("partial page started polling")
	}
	cc.broken, cc.offsets = false, nil
	agy.rows, agy.reply = []session.Info{{ID: "s", Activity: session.Pending}}, observeCard("existing")
	scan(wakeEvent{"agy", "s", "approval"})
	if !slices.Equal(cc.offsets, []int{0, 2, 4}) || len(cc.reads) != 1 || cc.reads[0].SessionID != "s" {
		t.Fatal("unexpected catalog walk", cc.offsets, cc.reads)
	}
	cc.broken = true
	scan()
	cc.broken = false
	scan()
	cc.reply, agy.reply = observeCard("second"), observeCard("second")
	scan(wakeEvent{"cc", "s", "approval"}, wakeEvent{"agy", "s", "approval"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if len(o.scan(ctx, adapters, time.Now())) != 0 || cc.closes != 5 || agy.closes != 5 {
		t.Fatal("runtime leak or read after cancellation")
	}
}

func TestWakeObserverDesktopWaitAndTurnChange(t *testing.T) {
	var o wakeObserver
	h := &observeHost{rows: []session.Info{{ID: "s", Activity: session.Running}}, desktop: true}
	adapters := agents.Registry{observeAdapter{name: "cc", host: h}}
	start := time.Now()
	sample := func(s int, turn string, notice bool, want ...wakeEvent) {
		t.Helper()
		h.reply = message.Delta{SessionID: "s", TurnID: turn, State: "running", DesktopApprovalPending: notice}
		if got := o.scan(t.Context(), adapters, start.Add(time.Duration(s)*time.Second)); !slices.Equal(got, want) {
			t.Fatalf("at %ds: %v", s, got)
		}
	}
	event := wakeEvent{"cc", "s", "approval"}
	sample(0, "first", true)
	sample(5, "first", true)
	sample(10, "first", false)
	sample(15, "first", true, event)
	sample(20, "first", true)
	sample(25, "next", true, event)
	h.rows[0].Activity = session.Idle
	sample(35, "", false) // time in the previous turn does not count
	if len(h.reads) != 6 || !h.reads[0].IncludeDesktopApproval {
		t.Fatal("wrong desktop probe")
	}
}

func TestWakeObserverDoneRequiresObservedLongTask(t *testing.T) {
	var o wakeObserver
	h := &observeHost{rows: []session.Info{
		{ID: "idle", Activity: session.Running}, {ID: "failed", Activity: session.Running},
		{ID: "stopped", Activity: session.Running}, {ID: "short", Activity: session.Running},
		{ID: "old", Activity: session.Failed}, {ID: "lost", Activity: session.Running},
		{ID: "gone", Activity: session.Running},
	}}
	adapters := agents.Registry{observeAdapter{name: "codex", host: h}}
	start := time.Now()
	check := func(after time.Duration, want ...wakeEvent) {
		t.Helper()
		if got := o.scan(t.Context(), adapters, start.Add(after)); !slices.Equal(got, want) {
			t.Fatal("unexpected completion", got)
		}
	}
	check(0)
	h.rows[3].Activity = session.Idle
	h.rows[5].Activity = session.Unknown
	h.rows = h.rows[:6]
	check(30*time.Second - time.Millisecond)
	h.rows[0].Activity, h.rows[1].Activity, h.rows[2].Activity = session.Idle, session.Failed, session.Cancelled
	h.rows[5].Activity = session.Idle
	check(30*time.Second, wakeEvent{"codex", "idle", "done"}, wakeEvent{"codex", "failed", "done"}, wakeEvent{"codex", "stopped", "done"})
	check(time.Minute)
	if len(h.reads) != 0 || len(o.active["codex"]) != 0 {
		t.Fatal("unnecessary reads or retained old tasks")
	}
}

type observeNativeHost struct {
	agents.Runtime
	card     approval.Ref
	desktop  bool
	activity session.Activity
	polls    int
}

func (h *observeNativeHost) Capabilities() []string {
	return []string{"session.list", "session.read", "approval.decision", "approval.desktop-prompt"}
}
func (h *observeNativeHost) WakeActivity(context.Context) ([]session.Info, error) {
	return []session.Info{{ID: "s", Activity: h.activity}}, nil
}
func (h *observeNativeHost) WakeStatus(context.Context, string) (string, approval.Ref, bool, error) {
	h.polls++
	return "turn", h.card, h.desktop, nil
}
func (h *observeNativeHost) Close() error { return nil }

func TestWakeObserverUsesMetadataAndRejectsUnrelatedSignals(t *testing.T) {
	var o wakeObserver
	h := &observeNativeHost{activity: session.Running}
	adapters := agents.Registry{observeAdapter{name: "codex", host: h}, observeAdapter{name: "cc", host: h}, pageAdapter{}}
	// An index-only runtime should never be asked to read a pending row.
	if got := o.scan(t.Context(), adapters[2:], time.Now()); len(got) != 0 {
		t.Fatal("index alone was treated as an approval", got)
	}
	adapters = adapters[:2]
	scan := func(want ...wakeEvent) {
		t.Helper()
		if got := o.scan(t.Context(), adapters, time.Now()); !slices.Equal(got, want) {
			t.Fatal("unexpected wake", got)
		}
	}
	scan()
	if h.polls != 1 {
		t.Fatal("queried ordinary running thread")
	}
	h.activity, h.desktop = session.Pending, true
	scan(wakeEvent{"cc", "s", "approval"})
	h.desktop = false
	h.card = observeCard("first").Ref
	h.card.TurnID = "unrelated"
	scan()
	h.card.TurnID = "turn"
	scan(wakeEvent{"codex", "s", "approval"}, wakeEvent{"cc", "s", "approval"})
	scan()
}
