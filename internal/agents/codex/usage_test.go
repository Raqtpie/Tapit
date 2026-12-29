package codex

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"testing"
	"time"

	"tapit/internal/localipc"
	"tapit/protocol/device"
)

func TestUsageReadsOnlyCodexSubscriptionWindows(t *testing.T) {
	f := newSessionFixture(t)
	read := func(response any) *device.Usage {
		t.Helper()
		result := make(chan *device.Usage, 1)
		go func() { result <- f.client.Usage(t.Context()) }()
		req := f.next("account/rateLimits/read")
		var params object
		if json.Unmarshal(req.Params, &params) != nil || len(params) != 1 || params["excludeResetCreditDetails"] != true {
			t.Fatal("expected an account-wide read without credit details")
		}
		if response == nil {
			req.send(object{"id": req.ID, "error": object{"code": -32601, "message": "unsupported"}})
		} else {
			req.reply(response)
		}
		return <-result
	}

	short := time.Now().Add(time.Hour).Unix()
	long := time.Now().Add(24 * time.Hour).Unix()
	primary := object{"usedPercent": 27, "windowDurationMins": 300, "resetsAt": short}
	secondary := object{"usedPercent": 100, "windowDurationMins": 10080, "resetsAt": long}
	legacy := object{"planType": "plus", "primary": primary}
	codex := object{"limitId": "codex", "planType": "pro", "primary": primary, "secondary": secondary,
		"credits": object{"unlimited": true, "balance": "private"}, "individualLimit": object{"remainingPercent": 91}}
	want := []device.UsageWindow{
		{WindowMinutes: 300, Remaining: 73, ResetsAt: short},
		{WindowMinutes: 10080, Remaining: 0, ResetsAt: long},
	}
	got := read(object{"accountId": "private", "rateLimits": legacy, "rateLimitsByLimitId": object{"codex": codex, "other": legacy}})
	if got == nil || !slices.Equal(got.Windows, want) {
		t.Fatalf("wrong metered windows: %+v", got)
	}
	if got := read(object{"rateLimits": legacy}); got == nil || !slices.Equal(got.Windows, want[:1]) {
		t.Fatalf("single-bucket response: %+v", got)
	}
	for _, missing := range []any{
		nil, object{}, object{"rateLimits": object{"planType": "pro", "credits": object{"hasCredits": true}}},
		object{"rateLimits": legacy, "rateLimitsByLimitId": object{"other": legacy}},
		object{"rateLimits": object{"planType": "pro", "primary": object{"usedPercent": "27"}}},
	} {
		if read(missing) != nil {
			t.Fatal("unavailable limits retained a previous window or used an unrelated bucket")
		}
	}
}

func TestUsageFiltersPlansAndInvalidWindows(t *testing.T) {
	const now int64 = 2_000_000_000
	valid := rateLimitWindow{UsedPercent: new(0), WindowDurationMins: 300, ResetsAt: now + 15}
	for _, plan := range []string{"", "free", "unknown", "apiKey", "self_serve_business_usage_based", "enterprise_cbp_usage_based", "future"} {
		if (rateLimits{PlanType: plan, Primary: valid}).usage(now) != nil {
			t.Fatalf("accepted plan %q", plan)
		}
	}
	if (rateLimits{LimitID: "other", PlanType: "plus", Primary: valid}).usage(now) != nil {
		t.Fatal("accepted a non-Codex limit")
	}
	for _, w := range []rateLimitWindow{
		{nil, 300, now + 1}, {new(-1), 300, now + 1}, {new(101), 300, now + 1},
		{new(1), 0, now + 1}, {new(1), -1, now + 1}, {new(1), 300, 0},
		{new(1), 300, now - 1}, {new(1), 300, now}, {new(1), 300, now * 1000},
	} {
		limits := rateLimits{PlanType: "business", Primary: w}
		if limits.usage(now) != nil {
			t.Fatal("invented quota for an invalid or expired window")
		}
		limits.Secondary = valid
		got := limits.usage(now)
		if got == nil || len(got.Windows) != 1 || got.Windows[0].Remaining != 100 {
			t.Fatal("lost a current window with explicit zero usage")
		}
	}
	got := (rateLimits{PlanType: "team", Primary: valid, Secondary: valid}).usage(now)
	if got == nil || len(got.Windows) != 1 {
		t.Fatal("duplicate durations")
	}
}

func TestUsageAccountChangeInvalidatesPendingRead(t *testing.T) {
	f := newSessionFixture(t)
	c := f.client
	instance, before := c.instance, c.UsageSource()
	result := make(chan *device.Usage, 1)
	read := func(event string) *device.Usage {
		t.Helper()
		go func() { result <- c.Usage(t.Context()) }()
		req := f.next("account/rateLimits/read")
		req.send(object{"method": event, "params": object{}})
		req.reply(object{"rateLimits": object{"planType": "plus", "primary": object{
			"usedPercent": 15, "windowDurationMins": 300, "resetsAt": time.Now().Add(time.Hour).Unix(),
		}}})
		return <-result
	}
	if read("account/updated") != nil {
		t.Fatal("returned limits from before an account change")
	}
	after := c.UsageSource()
	if before == "" || after == "" || before == after || c.instance != instance {
		t.Fatal("an account change must rotate only the usage source")
	}
	if u := read("account/rateLimits/updated"); !u.ValidFor("codex") || c.UsageSource() != after {
		t.Fatal("a routine limits update invalidated the current read")
	}
	sendEvent(c, "account/updated", nil, "")
	if next := c.UsageSource(); next == "" || next == before || next == after || c.instance != instance {
		t.Fatal("another account change reused an old source")
	}
}

func TestUsageCancellation(t *testing.T) {
	f := newSessionFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if f.client.Usage(ctx) != nil {
		t.Fatal("returned quota on cancelled read")
	}
	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	result := make(chan *device.Usage, 1)
	go func() { result <- f.client.Usage(ctx) }()
	f.next("account/rateLimits/read")
	cancel()
	if <-result != nil {
		t.Fatal("returned quota after cancellation")
	}
}

// Cancel the consumer inside the actual frame write, after initialization.
type cancelUsageWrite struct {
	net.Conn
	armed <-chan context.CancelFunc
}

func (c cancelUsageWrite) Write(p []byte) (int, error) {
	select {
	case cancel := <-c.armed:
		cancel()
	default:
	}
	return c.Conn.Write(p)
}

func TestUsageCancellationDuringWriteKeepsSharedSocket(t *testing.T) {
	f := newSessionFixture(t)
	armed := make(chan context.CancelFunc, 1)
	c, err := dialSocket(t.Context(), f.client.cfg, func(ctx context.Context, path string) (net.Conn, error) {
		conn, err := localipc.DialContext(ctx, path)
		if err != nil {
			return nil, err
		}
		return cancelUsageWrite{conn, armed}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.shutdown()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	armed <- cancel
	if c.Usage(ctx) != nil || ctx.Err() == nil {
		t.Fatal("quota read was not cancelled mid-write")
	}
	if err := c.call(t.Context(), "thread/list", object{}, nil); err != nil {
		t.Fatal("quota cancellation interrupted the shared connection", err)
	}
}
