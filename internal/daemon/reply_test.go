package daemon

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/security"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type replyStore struct{ *stopStore }

func (replyStore) CheckLink(context.Context, repo.Link) error { return nil }

type replyRuntime struct {
	agents.Runtime
	entered chan context.Context
}

func (*replyRuntime) Capabilities() []string {
	return []string{"session.read", "session.start", "session.history", "session.list"}
}
func (*replyRuntime) Close() error { return nil }
func (*replyRuntime) Read(_ context.Context, q session.Read) (protocol.Payload, error) {
	d := message.Delta{SessionID: q.SessionID, TurnID: "t", State: "running"}
	switch q.SessionID {
	case "invalid":
		d.Offset = -1
	case "escaped":
		d.Text = strings.Repeat("<", protocol.MaxBytes/4) // JSON escapes each character.
	}
	return d, nil
}
func (*replyRuntime) History(context.Context, session.History) (session.Page, error) {
	return session.Page{SessionID: "other", Entries: []session.Entry{}}, nil
}
func (*replyRuntime) List(context.Context, session.List) (session.Snapshot, error) {
	return session.Snapshot{Agent: "agy", Sessions: []session.Info{{ID: ""}}}, nil
}
func (h *replyRuntime) Start(ctx context.Context, q session.Start) (session.Info, error) {
	switch q.Text {
	case "not-queued":
		return session.Info{}, agents.ErrStartNotDispatched
	case "wait":
		h.entered <- ctx
		<-ctx.Done()
		return session.Info{}, ctx.Err()
	case "oversize":
		return session.Info{ID: "new", Project: q.Project, Title: strings.Repeat("x", protocol.MaxBytes)}, nil
	}
	return session.Info{ID: "new", Project: "other"}, nil
}

func TestStartPreflightIsDistinctFromUnconfirmedCreation(t *testing.T) {
	store := &stopStore{seen: map[string]bool{}}
	h := &replyRuntime{}
	for _, tc := range []struct{ agent, text, code string }{
		{"cc", "not-queued", "start_not_dispatched"},
		{"cc", "wrong-project", "creation_not_confirmed"},
		{"agy", "not-queued", "start_not_dispatched"},
		{"codex", "not-queued", "start_not_dispatched"},
	} {
		q := hostRequest{ID: tc.agent + tc.text, Agent: tc.agent, Body: &session.Start{Agent: tc.agent, Project: "p", Text: tc.text}}
		reg := agents.Registry{prepareAdapter{name: tc.agent, runtime: h}}
		for _, want := range []string{tc.code, "duplicate_or_revoked"} {
			res, ok := deviceReply(t.Context(), store, repo.Link{}, q, reg).(session.Result)
			if !ok || res.Accepted || res.Code != want {
				t.Fatalf("%s %s expected %s, got %#v", tc.agent, tc.text, want, res)
			}
		}
	}
}

// Both ends are ephemeral. net.Pipe uses no sockets, listeners or relay.
func pipeControl(t *testing.T, ctx context.Context, deviceID string, store repo.Store, reg agents.Registry) (*tls.Conn, <-chan error) {
	t.Helper()
	cert := func() tls.Certificate {
		c, err := security.Identity(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	host, phone := cert(), cert()
	link := repo.Link{DeviceID: deviceID, PeerPin: security.Pin(phone.Leaf)}
	local, remote := net.Pipe()
	t.Cleanup(func() { local.Close() })
	roots := x509.NewCertPool()
	roots.AddCert(host.Leaf)
	config := &tls.Config{ServerName: "tapit.local", RootCAs: roots, Certificates: []tls.Certificate{phone}, MinVersion: tls.VersionTLS13}
	config.NextProtos = []string{security.ControlALPN}
	c := tls.Client(local, config)
	if err := local.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		defer remote.Close()
		done <- servePeer(ctx, store, host, remote, link, reg)
	}()
	if err := c.HandshakeContext(ctx); err != nil || c.ConnectionState().NegotiatedProtocol != security.ControlALPN {
		t.Fatal("unexpected protocol", c.ConnectionState().NegotiatedProtocol, err)
	}
	return c, done
}

// The same authenticated connection must survive both invalid adapter
// replies and otherwise valid frames over the wire budget.
func TestMalformedReplyKeepsStream(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store := replyStore{&stopStore{seen: map[string]bool{}}}
	h := &replyRuntime{entered: make(chan context.Context, 1)}
	reg := agents.Registry{prepareAdapter{name: "agy", runtime: h}}
	c, done := pipeControl(t, ctx, "synthetic", store, reg)
	write := func(id string, p protocol.Payload) {
		t.Helper()
		f := protocol.Frame{ID: id, Body: p}
		switch p.(type) {
		case protocol.SessionRead, protocol.SessionHistory:
			f.Agent = "agy"
		}
		buf, err := f.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if err = security.Write(c, buf); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string) protocol.Payload {
		t.Helper()
		out, err := security.Read(c)
		if err != nil {
			t.Fatal(id, err)
		}
		f, err := protocol.Decode(out)
		if err != nil || f.ReplyTo != id {
			t.Fatal("misrouted response", id, f.ReplyTo, err)
		}
		return f.Body
	}
	write("hello", protocol.DeviceHello{DeviceID: "synthetic", Offer: protocol.ClientOffer()})
	if _, ok := read("hello").(*protocol.DeviceSnapshot); !ok {
		t.Fatal("missing device snapshot")
	}
	for _, tc := range []struct {
		id      string
		request protocol.Payload
		code    string
	}{
		{"offset", protocol.SessionRead{SessionID: "invalid"}, "not_available"},
		{"size", protocol.SessionRead{SessionID: "escaped"}, "not_available"},
		{"list", protocol.SessionList{Agent: "agy"}, "not_available"},
		{"history", protocol.SessionHistory{SessionID: "s"}, "not_available"},
		{"project", session.Start{Agent: "agy", Project: "p", Text: "wrong-project"}, "creation_not_confirmed"},
		{"start", session.Start{Agent: "agy", Project: "p", Text: "oversize"}, "creation_not_confirmed"},
		{"start", session.Start{Agent: "agy", Project: "p", Text: "oversize"}, "duplicate_or_revoked"},
	} {
		write(tc.id, tc.request)
		if r, ok := read(tc.id).(*session.Result); !ok || r.Accepted || r.Code != tc.code {
			t.Fatal(tc.id, r)
		}
	}
	write("good", protocol.SessionRead{SessionID: "good"})
	if d, ok := read("good").(*protocol.ReadResult); !ok || d.Delta == nil || d.SessionID() != "good" {
		t.Fatal("missing subsequent reply")
	}

	write("waiting", session.Start{Agent: "agy", Project: "p", Text: "wait"})
	select {
	case q := <-h.entered:
		if deadline, ok := q.Deadline(); !ok || time.Until(deadline) < 50*time.Second || time.Until(deadline) > 55*time.Second {
			t.Fatal("wrong AGY start budget")
		}
		cancel()
		select {
		case <-q.Done():
		case <-time.After(time.Second):
			t.Fatal("parent cancellation ignored")
		}
	case <-time.After(time.Second):
		t.Fatal("start did not reach adapter")
	}
	c.NetConn().Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler did not exit")
	}
	if requestTimeout(&session.Start{Agent: "cc"}) != 33*time.Second || requestTimeout(&session.Read{}) != 33*time.Second {
		t.Fatal("changed unrelated deadline")
	}
}

type managedRuntime struct {
	*replyRuntime
	edits []session.Manage
}

func (*managedRuntime) Capabilities() []string { return []string{"session.archive"} }
func (r *managedRuntime) Manage(_ context.Context, q session.Manage) error {
	r.edits = append(r.edits, q)
	return nil
}
func TestManageRequiresConfirmationAndOneClaim(t *testing.T) {
	store := &stopStore{seen: map[string]bool{}}
	r := &managedRuntime{replyRuntime: &replyRuntime{}}
	reg := agents.Registry{prepareAdapter{name: "cc", runtime: r}}
	q := session.Manage{SessionID: "s", Project: "p", Action: "archive", Confirmed: false}
	post := func() session.Result {
		return deviceReply(t.Context(), store, repo.Link{}, hostRequest{ID: "m", Agent: "cc", Body: &q}, reg).(session.Result)
	}
	if post().Accepted {
		t.Fatal("unconfirmed archive")
	}
	q.Confirmed = true
	q.Action = "delete"
	if post().Accepted {
		t.Fatal("delete unsupported")
	}
	q.Action = "archive"
	if !post().Accepted || post().Code != "duplicate_or_revoked" || len(r.edits) != 1 || r.edits[0] != q {
		t.Fatal("edit lost, replayed or changed")
	}
}

type taskRuntime struct {
	*replyRuntime
	offered bool
	calls   []session.Task
}

func (r *taskRuntime) Capabilities() []string {
	if r.offered {
		return []string{"session.task"}
	}
	return nil
}
func (r *taskRuntime) Task(_ context.Context, q session.Task) error {
	r.calls = append(r.calls, q)
	return nil
}
func TestTaskIsSingleUseAndBoundToCC(t *testing.T) {
	store := &stopStore{seen: map[string]bool{}}
	r := &taskRuntime{replyRuntime: &replyRuntime{}}
	q := session.Task{SessionID: "source", ID: "original", Action: "start"}
	send := func(name string) session.Result {
		reg := agents.Registry{prepareAdapter{name: name, runtime: r}}
		return deviceReply(t.Context(), store, repo.Link{}, hostRequest{ID: "task-command", Agent: name, Body: &q}, reg).(session.Result)
	}
	if send("cc").Accepted {
		t.Fatal("unoffered task")
	}
	r.offered = true
	if send("codex").Accepted || send("agy").Accepted {
		t.Fatal("wrong task route")
	}
	if !send("cc").Accepted || send("cc").Code != "duplicate_or_revoked" || len(r.calls) != 1 || r.calls[0] != q {
		t.Fatal("suggested task replay or wrong target")
	}
}
