package daemon

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/device"
)

type usageHost struct {
	controlRuntime
	source string
	read   func(context.Context) *device.Usage
	calls  atomic.Int32
	closes atomic.Int32
}

func (h *usageHost) Close() error        { h.closes.Add(1); return nil }
func (h *usageHost) UsageSource() string { return h.source }
func (h *usageHost) Usage(ctx context.Context) *device.Usage {
	h.calls.Add(1)
	return h.read(ctx)
}

func usageSample(percent int) *device.Usage {
	return &device.Usage{Windows: []device.UsageWindow{
		{WindowMinutes: 300, Remaining: percent, ResetsAt: time.Now().Add(time.Hour).Unix()},
	}}
}

func TestUsageHelloKeepsControlsAvailable(t *testing.T) {
	wait := make(chan struct{})
	defer close(wait)
	slow := &usageHost{controlRuntime: controlRuntime{name: "codex"}, source: "current", read: func(ctx context.Context) *device.Usage {
		select {
		case <-wait:
		case <-ctx.Done():
		}
		return nil
	}}
	bad := &usageHost{read: func(context.Context) *device.Usage { return usageSample(-1) }}
	unimplemented := &prepareRuntime{capabilities: []string{"session.list", "agent.usage"}}
	reg := agents.Registry{
		prepareAdapter{name: "codex", runtime: slow},
		prepareAdapter{name: "cc", runtime: bad},
		prepareAdapter{name: "agy", runtime: unimplemented},
	}
	db := replyStore{&stopStore{seen: map[string]bool{}}}
	c, _ := pipeControl(t, t.Context(), "phone", db, reg)
	hello := func(o protocol.Offer) []protocol.Agent {
		t.Helper()
		res := controlRPC(t, c, "hello", "", protocol.DeviceHello{DeviceID: "phone", Offer: o})
		rows, ok := res.(*protocol.DeviceSnapshot)
		if !ok || len(rows.Agents) != 3 {
			t.Fatal("usage broke hello")
		}
		for _, a := range rows.Agents {
			if !a.Available || a.Usage != nil || !a.Offer.Has("controls", "session.list") {
				t.Fatal("slow or invalid measurement affected available actions", a)
			}
		}
		return rows.Agents
	}
	old := protocol.HostOffer([]string{"agent.route", "session.list", "session.context"})
	if hello(old)[0].Offer.Has("telemetry", "usage") || slow.calls.Load() != 0 || bad.calls.Load() != 0 {
		t.Fatal("legacy hello polled a provider")
	}
	active := hello(protocol.ClientOffer())
	if !active[0].Offer.Has("telemetry", "usage") || active[2].Offer.Has("telemetry", "usage") {
		t.Fatal("capability was not derived from the live runtime")
	}
	if r := controlRPC(t, c, "list", "", protocol.SessionList{Agent: "codex"}); r.Kind() != "session.snapshot" {
		t.Fatal("session list unavailable during usage request")
	}
	if hello(old)[0].Offer.Has("telemetry", "usage") || bad.calls.Load() != 1 || slow.calls.Load() != 1 {
		t.Fatal("renegotiation retained usage or repeated a read")
	}
}

func TestUsageRefreshSharedAcrossHellos(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		slow := &usageHost{source: "one", read: func(ctx context.Context) *device.Usage {
			time.Sleep(time.Second)
			if ctx.Err() != nil {
				return nil
			}
			return usageSample(0)
		}}
		groups := &device.Usage{Windows: []device.UsageWindow{{Model: "Group A", Remaining: 20}}}
		agy := &usageHost{source: "link", read: func(context.Context) *device.Usage { return groups }}
		local := &usageHost{read: func(context.Context) *device.Usage { return usageSample(61) }}
		router := &deviceRouter{adapters: agents.Registry{
			prepareAdapter{name: "codex", runtime: slow},
			prepareAdapter{name: "agy", runtime: agy},
			prepareAdapter{name: "cc", runtime: local},
		}}
		hello := func() []device.Agent { return router.snapshot(ctx, protocol.ClientOffer()).Agents }
		start := time.Now()
		first := hello()
		if time.Since(start) > usageGrace || slow.closes.Load() != 0 || first[0].Usage != nil ||
			first[1].Usage == nil || !slices.Equal(first[1].Usage.Windows, groups.Windows) || first[2].Usage == nil {
			t.Fatal("slow lookup blocked fast observations or closed the runtime mid-read")
		}
		first[1].Usage.Windows[0].Remaining = 99
		local.read = func(context.Context) *device.Usage { return nil }
		if next := hello(); next[1].Usage.Windows[0].Remaining != 20 || next[2].Usage != nil || slow.calls.Load() != 1 {
			t.Fatal("observation was aliased, retained without a generation, or polled twice")
		}
		time.Sleep(time.Second)
		if next := hello(); next[0].Usage == nil || next[0].Usage.Windows[0].Remaining != 0 ||
			slow.calls.Load() != 1 || agy.calls.Load() != 1 || local.calls.Load() != 3 || slow.closes.Load() != 3 {
			t.Fatal("next hello lost a slow observation or repeated the lookup")
		}
		time.Sleep(usageRefresh)
		slow.read = func(context.Context) *device.Usage { time.Sleep(time.Second); return nil }
		if next := hello(); next[0].Usage == nil || slow.calls.Load() != 2 {
			t.Fatal("refresh hid a recent observation while awaiting a response")
		}
		time.Sleep(time.Second)
		if next := hello(); next[0].Usage != nil || slow.calls.Load() != 2 {
			t.Fatal("failed refresh left stale readings or retried immediately")
		}
	})
}

func TestUsageTimeoutGenerationAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		late := &usageHost{source: "one", read: func(ctx context.Context) *device.Usage {
			<-ctx.Done()
			return usageSample(45)
		}}
		other := &usageHost{source: "two", read: func(context.Context) *device.Usage {
			u := usageSample(12)
			u.Windows[0].ResetsAt = time.Now().Unix() + 1
			return u
		}}
		router := &deviceRouter{adapters: agents.Registry{prepareAdapter{name: "codex", runtime: late}}}
		hello := func() *device.Usage { return router.snapshot(t.Context(), protocol.ClientOffer()).Agents[0].Usage }
		if hello() != nil {
			t.Fatal("unexpected first measurement")
		}
		time.Sleep(usageTimeout)
		if hello() != nil || late.closes.Load() != 2 || late.calls.Load() != 1 {
			t.Fatal("timeout was not enforced or retried immediately")
		}
		router.adapters[0] = prepareAdapter{name: "codex", runtime: other}
		if u := hello(); u == nil || u.Windows[0].Remaining != 12 {
			t.Fatal("stale failure cached for another host")
		}
		time.Sleep(time.Second)
		if hello() != nil || other.calls.Load() != 1 {
			t.Fatal("cached window survived its reset")
		}
		router.adapters[0] = prepareAdapter{name: "agy", runtime: other}
		other.read = func(context.Context) *device.Usage { return usageSample(60) }
		if hello() != nil {
			t.Fatal("subscription estimate leaked as AGY model usage")
		}
	})
}

func TestUsageOwnerDisconnectDoesNotPoisonAnotherPhone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan struct{})
		owner, disconnect := context.WithCancel(t.Context())
		defer disconnect()
		host := &usageHost{source: "shared", read: func(ctx context.Context) *device.Usage {
			close(started)
			<-ctx.Done()
			return usageSample(80)
		}}
		router := &deviceRouter{adapters: agents.Registry{prepareAdapter{name: "codex", runtime: host}}}
		hello := func(ctx context.Context) *device.Usage {
			return router.snapshot(ctx, protocol.ClientOffer()).Agents[0].Usage
		}
		first := make(chan *device.Usage, 1)
		go func() { first <- hello(owner) }()
		<-started
		if hello(t.Context()) != nil || <-first != nil || host.calls.Load() != 1 {
			t.Fatal("concurrent hellos did not share one pending read")
		}
		disconnect()
		synctest.Wait()
		host.read = func(context.Context) *device.Usage { return usageSample(17) }
		if got := hello(t.Context()); got == nil || got.Windows[0].Remaining != 17 || host.calls.Load() != 2 {
			t.Fatal("canceled result or stale failure crossed phones")
		}
	})
}

type switchingUsageHost struct {
	usageHost
	switched atomic.Bool
}

func (h *switchingUsageHost) UsageSource() string {
	if h.switched.Load() {
		return "new"
	}
	return "old"
}

func TestUsageAccountSwitchDuringHello(t *testing.T) {
	for _, mode := range []string{"cached", "refreshing"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				host := &switchingUsageHost{}
				host.read = func(context.Context) *device.Usage { return usageSample(80) }
				router := &deviceRouter{adapters: agents.Registry{prepareAdapter{name: "codex", runtime: host}}}
				hello := func() *device.Usage { return router.snapshot(t.Context(), protocol.ClientOffer()).Agents[0].Usage }
				if u := hello(); u == nil || u.Windows[0].Remaining != 80 {
					t.Fatal("missing initial observation")
				}
				if mode == "refreshing" {
					time.Sleep(usageRefresh)
					host.read = func(context.Context) *device.Usage {
						time.Sleep(2 * usageGrace)
						return usageSample(81)
					}
				}
				// A different agent holds the shared grace period open while
				// the original runtime reports a change of account.
				other := &usageHost{read: func(context.Context) *device.Usage {
					time.Sleep(usageGrace / 2)
					host.switched.Store(true)
					return nil
				}}
				router.adapters = append(router.adapters, prepareAdapter{name: "cc", runtime: other})
				if hello() != nil {
					t.Fatal("previous account appeared during the switch")
				}
				last := router.usage.latest["codex"]
				<-last.done
				if mode == "refreshing" && last.value != nil {
					t.Fatal("published a measurement that crossed accounts")
				}
				host.read = func(context.Context) *device.Usage { return usageSample(12) }
				if u := hello(); u == nil || u.Windows[0].Remaining != 12 || host.closes.Load() != 3 {
					t.Fatal("new account did not refresh or a lease leaked")
				}
			})
		})
	}
}
