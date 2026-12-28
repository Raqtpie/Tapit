package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"tapit/internal/agents"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Inject propagation delay in each direction of the phone's single TCP
// connection. Queue by arrival time so in-flight pushes overlap instead of
// serializing a sleep for every packet. TLS, relay and daemon stay real.
func delayedRelay(t *testing.T, addr string) (string, *atomic.Int64) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	delay := new(atomic.Int64)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		phone, e := ln.Accept()
		if e != nil {
			return
		}
		defer phone.Close()
		server, e := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if e != nil {
			return
		}
		defer server.Close()
		stop := context.AfterFunc(ctx, func() { phone.Close(); server.Close() })
		defer stop()
		type chunk struct {
			at    time.Time
			bytes []byte
		}
		var group sync.WaitGroup
		copyDelayed := func(from, to net.Conn) {
			queue := make(chan chunk, 64)
			group.Go(func() {
				defer close(queue)
				buf := make([]byte, 32<<10)
				for {
					n, e := from.Read(buf)
					if n > 0 {
						v := chunk{time.Now().Add(time.Duration(delay.Load())), slices.Clone(buf[:n])}
						select {
						case queue <- v:
						case <-ctx.Done():
							return
						}
					}
					if e != nil {
						return
					}
				}
			})
			group.Go(func() {
				defer cancel()
				for v := range queue {
					if wait := time.Until(v.at); wait > 0 {
						select {
						case <-time.After(wait):
						case <-ctx.Done():
							return
						}
					}
					if _, e := to.Write(v.bytes); e != nil {
						return
					}
				}
			})
		}
		copyDelayed(phone, server)
		copyDelayed(server, phone)
		group.Wait()
	}()
	t.Cleanup(func() { cancel(); ln.Close(); <-done })
	return ln.Addr().String(), delay
}

// The only simulated component is a local agent producing a known Unicode
// transcript on a wall clock, independently of how often it is polled.
type streamFixture struct {
	agents.Scaffold
	agents.Runtime
	mu                sync.Mutex
	start             time.Time
	text              []rune
	turn              string
	reads, stops, bad int
	disabled          bool
}

func (a *streamFixture) Open(context.Context) (agents.Runtime, error) { return a, nil }
func (a *streamFixture) Close() error                                 { return nil }
func (a *streamFixture) Capabilities() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.disabled {
		return nil
	}
	return []string{"session.read", "session.stop"}
}
func (a *streamFixture) begin(turn, text string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.turn, a.text = turn, []rune(text)
	a.reads, a.stops = 0, 0
	a.start = time.Now()
	return a.start
}
func (a *streamFixture) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reads++
	end := min(len(a.text), int(time.Since(a.start)/(20*time.Millisecond)))
	if q.SessionID != "sample" || q.TurnID != a.turn || q.Offset > end || q.Follow || q.Step != -1 && q.Step != 4 {
		a.bad++
		return nil, errLab
	}
	d := message.Delta{SessionID: q.SessionID, TurnID: a.turn, Step: 4, State: "running", Text: string(a.text[q.Offset:end]), Offset: end}
	if a.stops > 0 {
		d.State, d.Final = "cancelled", true
	} else if end == len(a.text) {
		d.State, d.Final = "completed", true
	}
	return d, nil
}
func (a *streamFixture) Stop(_ context.Context, q session.Stop) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stops++
	if a.stops != 1 || q.TurnID != a.turn || q.SessionID != "sample" || q.FromList || q.All {
		a.bad++
		return errLab
	}
	return nil
}

type streamPhone struct {
	t              *testing.T
	handle, device string
	adapter        *streamFixture
	link           *link
	delay          *atomic.Int64
}

func openStreamPhone(t *testing.T) *streamPhone {
	t.Helper()
	addr, db := local(t)
	host, e := security.Identity(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	offer, e := pairing.New(host, addr, time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { _, e := offer.Run(ctx, host, db); done <- e }()
	b, e := pair(offer.URI(), "isolated-stream")
	if e != nil {
		t.Fatal(e)
	}
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	adapter := &streamFixture{Scaffold: agents.Scaffold{ID: "sample"}}
	go func() { daemon.Manage(ctx, db, host, relay.Client{}, agents.Registry{adapter}); done <- nil }()
	t.Cleanup(func() { cancel(); <-done })
	endpoint, delay := delayedRelay(t, addr)
	b.Relay = endpoint
	l, snap, e := b.connect()
	if e != nil {
		t.Fatal(e)
	}
	handle := relay.NewChannel()
	links.Store(handle, l)
	t.Cleanup(func() { drop(handle) })
	if len(snap.Agents) != 1 || !slices.Contains(snap.Agents[0].Capabilities, "session.stream") {
		t.Fatal("missing negotiated session.stream")
	}
	return &streamPhone{t: t, handle: handle, device: b.Device, adapter: adapter, link: l, delay: delay}
}

func (p *streamPhone) request(body protocol.Payload) protocol.Payload {
	p.t.Helper()
	raw, e := json.Marshal(body)
	if e != nil {
		p.t.Fatal(e)
	}
	agent := p.adapter.ID
	if body.Kind() == "device.hello" {
		agent = ""
	}
	out, e := dispatch(command{Op: "request", Handle: p.handle, Agent: agent, Kind: body.Kind(), Body: raw})
	if e != nil {
		p.t.Fatal(body.Kind(), e)
	}
	return out["body"].(protocol.Payload)
}
func (p *streamPhone) read(q *protocol.SessionRead) *message.Delta {
	p.t.Helper()
	v := p.request(q)
	d, ok := v.(*message.Delta)
	if !ok || d.TurnID != q.TurnID || d.SessionID != q.SessionID || d.Reset || d.Offset-q.Offset != utf8.RuneCountInString(d.Text) {
		p.t.Fatalf("invalid stream response %T", v)
	}
	q.Step, q.Offset = d.Step, d.Offset
	return d
}
func (p *streamPhone) interrupt(rtt time.Duration) {
	p.t.Helper()
	p.delay.Store(int64(rtt / 2))
	a := p.adapter
	a.begin("interrupt", strings.Repeat("🌱", 500))
	q := &protocol.SessionRead{SessionID: "sample", TurnID: "interrupt", Step: -1, Follow: true}
	p.read(q)
	if p.link.follow == nil {
		p.t.Fatal("not subscribed")
	}
	time.Sleep(120 * time.Millisecond)
	started := time.Now()
	res := p.request(&session.Stop{Target: session.Target{SessionID: q.SessionID, TurnID: q.TurnID}})
	elapsed := time.Since(started)
	receipt, ok := res.(*session.Result)
	if !ok || !receipt.Accepted || p.link.follow != nil || elapsed > rtt+time.Second {
		p.t.Fatal("control blocked, lost or misrouted", elapsed)
	}
	q.Follow = false
	if d := p.read(q); !d.Final || d.State != "cancelled" {
		p.t.Fatal("stale push escaped after control")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stops != 1 || a.bad != 0 {
		p.t.Fatal("wrong or repeated control", a.stops, a.bad)
	}
	p.t.Logf("rtt=%s stop=%s executions=%d wrong_controls=%d", rtt, elapsed.Round(time.Millisecond), a.stops, a.bad)
}

func TestNativeFollowOverLocalRelay(t *testing.T) {
	p := openStreamPhone(t)
	p.interrupt(0)
	a := p.adapter
	a.begin("refresh", strings.Repeat("abc", 100))
	q := &protocol.SessionRead{SessionID: "sample", TurnID: "refresh", Step: -1, Follow: true}
	p.read(q)
	time.Sleep(80 * time.Millisecond)
	a.mu.Lock()
	a.disabled = true
	a.mu.Unlock()
	hello := &protocol.DeviceHello{DeviceID: p.device}
	if _, ok := p.request(hello).(*device.Snapshot); !ok || p.link.follow != nil {
		t.Fatal("hello did not interrupt stream")
	}
	if p.request(q) != (session.Result{Code: "not_available"}) {
		t.Fatal("stale subscription did not fail closed")
	}
	a.mu.Lock()
	a.disabled = false
	a.mu.Unlock()
	p.request(hello)
	p.read(q)
	if p.link.follow == nil {
		t.Fatal("no stream after hello")
	}
}

type streamStats struct {
	visible, wire         int
	first, longest, total time.Duration
}

func (p *streamPhone) measure(rtt time.Duration, follow bool) streamStats {
	p.t.Helper()
	p.delay.Store(int64(rtt / 2))
	turn := fmt.Sprintf("sample-%d-%t", rtt, follow)
	text := strings.Repeat("A你🌱日", 24)
	q := &protocol.SessionRead{SessionID: "sample", TurnID: turn, Step: -1, Follow: follow}
	var got strings.Builder
	var stats streamStats
	var last time.Time
	start := p.adapter.begin(turn, text)
	for {
		if p.link.follow == nil {
			stats.wire++
		}
		d := p.read(q)
		now := time.Now()
		if d.Text != "" {
			if last.IsZero() {
				stats.first = now.Sub(start)
			} else {
				stats.longest = max(stats.longest, now.Sub(last))
			}
			last = now
			stats.visible++
			got.WriteString(d.Text)
		}
		if d.Final {
			if d.State != "completed" || got.String() != text || p.link.follow != nil {
				p.t.Fatal("incomplete stream")
			}
			stats.total = now.Sub(start)
			break
		}
		if now.Sub(start) > 8*time.Second {
			p.t.Fatal("test agent did not finish")
		}
		if follow {
			time.Sleep(8 * time.Millisecond)
		} else {
			time.Sleep(100 * time.Millisecond)
		}
	}
	p.t.Logf("rtt=%s follow=%t text=%d exact=true first=%s longest_gap=%s finish=%s visible_frames=%d frames_per_second=%.1f wire_requests=%d",
		rtt, follow, q.Offset, stats.first.Round(time.Millisecond), stats.longest.Round(time.Millisecond), stats.total.Round(time.Millisecond), stats.visible, float64(stats.visible)/stats.total.Seconds(), stats.wire)
	return stats
}

// Opt in to the wall-clock comparison so ordinary package tests stay fast.
func TestIsolatedNativeFollowLatency(t *testing.T) {
	if os.Getenv("TAPIT_NATIVE_FOLLOW_BENCH") != "1" {
		t.Skip("set TAPIT_NATIVE_FOLLOW_BENCH=1 to compare live timing")
	}
	p := openStreamPhone(t)
	for _, rtt := range []time.Duration{0, 100 * time.Millisecond, 250 * time.Millisecond} {
		before := p.measure(rtt, false)
		after := p.measure(rtt, true)
		if after.visible <= before.visible || after.wire >= before.wire {
			t.Fatal("did not reach multiplexed stream behavior")
		}
		p.interrupt(rtt)
	}
}
