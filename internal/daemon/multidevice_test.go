package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/security"
	"tapit/internal/server"
	"tapit/internal/storage"
	repo "tapit/internal/storage/repository"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type countAdapter struct {
	agents.Adapter
	sink *countRuntime
}

func (countAdapter) Name() string                                   { return "codex" }
func (a countAdapter) Open(context.Context) (agents.Runtime, error) { return a.sink, nil }

type countRuntime struct {
	agents.Runtime
	calls atomic.Int32
}

func (c *countRuntime) Send(context.Context, message.Send) error { c.calls.Add(1); return nil }
func (c *countRuntime) Capabilities() []string                   { return []string{"message.send", "session.history"} }
func (c *countRuntime) Close() error                             { return nil }

func exchange(c *tls.Conn, frame protocol.Frame) (protocol.Payload, error) {
	if c.ConnectionState().NegotiatedProtocol != security.ControlALPN {
		return nil, errors.New("control ALPN not negotiated")
	}
	data, e := frame.Encode()
	if e != nil {
		return nil, e
	}
	if e = c.SetDeadline(time.Now().Add(5 * time.Second)); e != nil {
		return nil, e
	}
	if e = security.Write(c, data); e != nil {
		return nil, e
	}
	response, e := security.Read(c)
	if e != nil {
		return nil, e
	}
	f, e := protocol.Decode(response)
	if e != nil || f.ReplyTo != frame.ID || f.Agent != "" {
		return nil, errors.New("invalid reply for device")
	}
	return f.Body, nil
}

func (c *countRuntime) History(_ context.Context, v session.History) (session.Page, error) {
	return session.Page{SessionID: v.SessionID, Entries: []session.Entry{{Role: "assistant", Text: v.Reader}}}, nil
}

type phoneLab struct {
	store   repo.Store
	links   []repo.Link
	runtime *countRuntime
	connect func(int) *tls.Conn
}

func newPhoneLab(t *testing.T, count int, timeout time.Duration) phoneLab {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	t.Cleanup(cancel)
	identity := func() tls.Certificate {
		c, e := security.Identity(t.TempDir())
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	host := identity()
	phones := make([]tls.Certificate, count)
	for i := range phones {
		phones[i] = identity()
	}
	storeCfg := storage.Config{Driver: "sqlite"}
	storeCfg.SQLite.Path = filepath.Join(t.TempDir(), "tapit.db")
	db, err := storage.Open(ctx, storeCfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	rc := relay.Client{Home: t.TempDir()}
	key, err := rc.RegisterKey(addr)
	if err != nil {
		t.Fatal(err)
	}
	h, err := server.NewRestricted([]string{key})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	t.Cleanup(h.Close)
	var links []repo.Link
	for i, cert := range phones {
		l := repo.Link{DeviceID: fmt.Sprint("phone-", i), Channel: relay.NewChannel(), Relay: addr, PeerPin: security.Pin(cert.Leaf)}
		if err := db.CreateDevice(ctx, repo.Device{ID: l.DeviceID, Name: "Tapit Android", CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if err := db.CreateLink(ctx, l); err != nil {
			t.Fatal(err)
		}
		links = append(links, l)
	}
	runtime := &countRuntime{}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		Manage(ctx, db, host, rc, agents.Registry{countAdapter{sink: runtime}})
	}()
	t.Cleanup(func() { cancel(); <-stopped })
	roots := x509.NewCertPool()
	roots.AddCert(host.Leaf)
	connect := func(i int) *tls.Conn {
		t.Helper()
		until := time.Now().Add(8 * time.Second)
		for {
			raw, e := relay.Stream(ctx, addr, links[i].Channel, relay.Mobile)
			if e != nil {
				if ctx.Err() != nil || time.Now().After(until) {
					t.Fatal(e)
				}
				time.Sleep(40 * time.Millisecond)
				continue
			}
			c := tls.Client(raw, &tls.Config{RootCAs: roots, ServerName: "tapit.local", Certificates: []tls.Certificate{phones[i]}, MinVersion: tls.VersionTLS13, NextProtos: []string{security.ControlALPN}})
			if e = c.HandshakeContext(ctx); e != nil {
				raw.Close()
				t.Fatal(e)
			}
			data, e := exchange(c, protocol.Frame{ID: "hi", Body: protocol.DeviceHello{Offer: protocol.ClientOffer(), DeviceID: links[i].DeviceID}})
			snapshot, ok := data.(*protocol.DeviceSnapshot)
			if !ok || e != nil || len(snapshot.Agents) != 1 || !snapshot.Agents[0].Available || snapshot.Agents[0].Name != "codex" ||
				!snapshot.Agents[0].Offer.Has("controls", "agent.route") ||
				!snapshot.Agents[0].Offer.Has("controls", "session.history") ||
				!snapshot.Agents[0].Offer.Has("controls", "message.send") {
				t.Fatalf("device %d did not negotiate Codex send and history, snapshot=%+v err=%v", i, snapshot, e)
			}
			t.Cleanup(func() { raw.Close() })
			return c
		}
	}

	return phoneLab{db, links, runtime, connect}
}

const testSessionID = "codex:01020304-0506-0708-090a-0b0c0d0e0f10"

func checkSend(t *testing.T, c *tls.Conn, id string, accepted bool) {
	t.Helper()
	f := protocol.Frame{ID: id, Agent: "codex", Body: message.Send{SessionID: testSessionID, Text: "fixture"}}
	data, e := exchange(c, f)
	result, ok := data.(*session.Result)
	if e != nil || !ok || result.Accepted != accepted || (accepted && result.Code != "submitted") || (!accepted && result.Code != "duplicate_or_revoked") {
		t.Errorf("failed delivery check: %v %v", data, e)
	}
}

func checkHistory(t *testing.T, c *tls.Conn, requestID, deviceID string) bool {
	t.Helper()
	body, err := exchange(c, protocol.Frame{ID: requestID, Agent: "codex", Body: protocol.SessionHistory{SessionID: testSessionID}})
	page, ok := body.(*session.Page)
	if err != nil || !ok || page.SessionID != testSessionID || len(page.Entries) != 1 || page.Entries[0].Text != deviceID {
		t.Errorf("incorrect history routing on %s for %s: %v", requestID, deviceID, err)
		return false
	}
	return true
}

// One daemon, two independently authenticated phones, two real relay rooms.
// The same request ID is legitimate on different phones but cannot be reused
// after reconnecting the first phone. Revoking one must leave the other live.
func TestTwoDevicesReplayAndSelectiveRevocation(t *testing.T) {

	lab := newPhoneLab(t, 2, 25*time.Second)
	a, b := lab.connect(0), lab.connect(1)
	var wg sync.WaitGroup
	for i, c := range []*tls.Conn{a, b} {
		wg.Go(func() {
			if checkHistory(t, c, "same-history-id", lab.links[i].DeviceID) {
				checkSend(t, c, "same-id", true)
			}
		})
	}
	wg.Wait()
	_ = a.Close()
	a = lab.connect(0)
	checkSend(t, a, "same-id", false)
	if err := lab.store.RevokeDevice(t.Context(), lab.links[0].DeviceID, time.Now()); err != nil {
		t.Fatal(err)
	}
	_ = a.SetReadDeadline(time.Now().Add(4 * time.Second))
	if _, err := a.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal("revocation did not close the selected connection")
	}
	checkSend(t, b, "still-authorized", true)
	checkSend(t, b, "same-id", false)
	if lab.runtime.calls.Load() != 3 {
		t.Fatal("unexpected submissions", lab.runtime.calls.Load())
	}
}

// Opt-in, relay only. Run with TAPIT_SOAK_DURATION=15m and go test -timeout 17m.
// No desktop, user profile or external connection is used.
func TestMultiDeviceRelaySoak(t *testing.T) {
	raw := os.Getenv("TAPIT_SOAK_DURATION")
	if raw == "" {
		t.Skip("set TAPIT_SOAK_DURATION to run the soak test")
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration < time.Second || duration > 24*time.Hour {
		t.Fatal("invalid TAPIT_SOAK_DURATION")
	}
	const count = 8
	lab := newPhoneLab(t, count, duration+time.Minute)
	conns := make([]*tls.Conn, count)
	for i := range conns {
		conns[i] = lab.connect(i)
	}
	start := time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var rounds, changes, writes int
	for time.Since(start) < duration {
		// Reconnect one client every ten rounds and replay its previous request ID.
		if rounds > 0 && rounds%10 == 0 {
			i := changes % count
			conns[i].Close()
			conns[i] = lab.connect(i)
			checkSend(t, conns[i], fmt.Sprint(rounds-10), false)
			changes++
		}
		id := fmt.Sprint(rounds)
		var wg sync.WaitGroup
		for i, c := range conns {
			wg.Go(func() {
				if !checkHistory(t, c, "read-"+id, lab.links[i].DeviceID) {
					return
				}
				if rounds%10 == 0 {
					checkSend(t, c, id, true)
					checkSend(t, c, id, false)
				}
			})
		}
		wg.Wait()
		if t.Failed() {
			return
		}
		if rounds%10 == 0 {
			writes += count
		}
		rounds++
		if rounds%60 == 0 {
			t.Logf("rounds=%d, committed=%d, reconnects=%d", rounds, lab.runtime.calls.Load(), changes)
		}
		<-tick.C
	}
	if got := int(lab.runtime.calls.Load()); got != writes {
		t.Fatalf("want %d submissions, got %d", writes, got)
	}
	t.Logf("phones=%d elapsed=%v reads=%d committed=%d duplicates_refused=%d reconnects=%d", count, time.Since(start), rounds*count, writes, writes+changes, changes)
}
