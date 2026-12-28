package daemon

import (
	"context"
	"crypto/tls"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/security"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

type followRuntime struct {
	agents.Runtime
	read         func(context.Context, session.Read, int) (protocol.Payload, error)
	reads, sends atomic.Int32
	lost         atomic.Bool
}

func (*followRuntime) Close() error { return nil }
func (a *followRuntime) Capabilities() []string {
	if a.lost.Load() {
		return []string{"session.stream", "message.send"}
	}
	return []string{"session.read", "message.send", "approval.decision", "approval.desktop-prompt", "question.answer"}
}
func (a *followRuntime) Read(ctx context.Context, q session.Read) (protocol.Payload, error) {
	if q.Follow || !q.IncludeHostLifetime {
		return nil, errors.New("link metadata reached host or lost policy")
	}
	return a.read(ctx, q, int(a.reads.Add(1)))
}
func (a *followRuntime) Send(context.Context, message.Send) error { a.sends.Add(1); return nil }

func followPeer(t *testing.T, a *followRuntime) (*tls.Conn, *revocableControlStore, <-chan error) {
	t.Helper()
	db := &revocableControlStore{replyStore{&stopStore{seen: map[string]bool{}}}, atomic.Bool{}}
	reg := agents.Registry{prepareAdapter{name: "cc", runtime: a}}
	c, done := pipeControl(t, t.Context(), "phone", db, reg)
	body := controlRPC(t, c, "hello", "", protocol.DeviceHello{DeviceID: "phone", Offer: protocol.ClientOffer()})
	if snap, ok := body.(*protocol.DeviceSnapshot); !ok || !snap.Agents[0].Offer.Has("controls", "session.stream") {
		t.Fatal("missing negotiated stream")
	}
	return c, db, done
}
func sendFollow(t *testing.T, c *tls.Conn) {
	t.Helper()
	data, err := (protocol.Frame{ID: "observe", Agent: "cc", Body: protocol.SessionRead{Follow: true, SessionID: "s", TurnID: "t", Step: -1}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err = security.Write(c, data); err != nil {
		t.Fatal(err)
	}
}
func receiveFollow(t *testing.T, c *tls.Conn) protocol.Frame {
	t.Helper()
	data, err := security.Read(c)
	if err != nil {
		t.Fatal(err)
	}
	f, err := protocol.Decode(data)
	if err != nil || f.Agent != "" || f.ReplyTo != "observe" {
		t.Fatal("wrong correlation", f, err)
	}
	return f
}
func sample(q session.Read, text string) message.Delta {
	return message.Delta{SessionID: q.SessionID, TurnID: q.TurnID, Step: q.Step, Offset: q.Offset + len([]rune(text)), Text: text, State: "running"}
}

func TestFollowBoundedOrderedAndOrdinaryReads(t *testing.T) {
	a := &followRuntime{}
	a.read = func(_ context.Context, q session.Read, n int) (protocol.Payload, error) {
		d := sample(q, "界🌲")
		d.Step = n
		if n == 2 {
			d.Reset = true
			d.Text = "字"
			d.Offset = 1
		}
		return d, nil
	}
	c, _, _ := followPeer(t, a)
	sendFollow(t, c)
	ids := map[string]bool{}
	for i := 1; i <= protocol.MaxFollowFrames; i++ {
		f := receiveFollow(t, c)
		if ids[f.ID] || f.ID == "" {
			t.Fatal("duplicate id")
		}
		ids[f.ID] = true
		r, ok := f.Body.(*protocol.ReadResult)
		offset := 2 * i
		if i >= 2 {
			offset -= 3
		}
		if !ok || r.Delta == nil || r.Delta.Offset != offset || r.Delta.Step != i || r.Delta.Reset != (i == 2) || r.More != (i < protocol.MaxFollowFrames) {
			t.Fatal("wrong stream frame", i, r)
		}
	}
	body := controlRPC(t, c, "normal", "cc", protocol.SessionRead{SessionID: "s", TurnID: "t", Step: -1})
	if body.(*protocol.ReadResult).More {
		t.Fatal("ordinary read became a subscription")
	}
	time.Sleep(2 * followSample)
	if a.reads.Load() != protocol.MaxFollowFrames+1 {
		t.Fatal("continued without opt-in")
	}
}

func TestFollowStopsAtInteractionsAndInvalidResults(t *testing.T) {
	for _, kind := range []string{"final", "turn", "desktop", "approval", "question", "error", "malformed", "large", "unsupported"} {
		t.Run(kind, func(t *testing.T) {
			a := &followRuntime{}
			a.read = func(_ context.Context, q session.Read, n int) (protocol.Payload, error) {
				if n == 1 {
					if kind == "unsupported" {
						a.lost.Store(true)
					}
					return sample(q, "a"), nil
				}
				d := sample(q, "")
				switch kind {
				case "final":
					d.Final, d.State = true, "completed"
				case "turn":
					d.TurnID, d.Reset, d.Offset = "changed", true, 0
				case "desktop":
					d.DesktopApprovalPending = true
				case "question":
					return question.Request{Ref: question.Ref{SessionID: "s", TurnID: "t", QuestionID: "q", CallID: "c", InstanceID: "i"}, Questions: []question.Question{{ID: "choice", Question: "Pick", Options: []question.Option{{Label: "Yes"}}}}}, nil
				case "approval":
					return approval.Request{Ref: approval.Ref{ApprovalID: "a", SessionID: "s", TurnID: "t", CallID: "c", InstanceID: "i"}, HostManaged: true, Details: &approval.Details{Operation: "create", TargetKind: "file", Target: "test.txt", Content: "fixture", Negative: "decline"}}, nil
				case "malformed":
					d.Offset += 10
				case "large":
					d = sample(q, strings.Repeat("<", protocol.MaxBytes/4))
				default:
					return nil, errors.New("host unavailable")
				}
				return d, nil
			}
			c, _, _ := followPeer(t, a)
			sendFollow(t, c)
			if !receiveFollow(t, c).Body.(*protocol.ReadResult).More {
				t.Fatal("no stream")
			}
			end := receiveFollow(t, c)
			switch v := end.Body.(type) {
			case *protocol.ReadResult:
				if v.More {
					t.Fatal("terminal continued")
				}
				switch kind {
				case "final":
					if !v.Delta.Final {
						t.Fatal("lost terminal")
					}
				case "turn":
					if v.Delta.TurnID != "changed" || !v.Delta.Reset {
						t.Fatal("missing turn reset")
					}
				case "approval":
					if v.Approval == nil {
						t.Fatal("lost approval")
					}
				case "question":
					if v.Question == nil {
						t.Fatal("lost question")
					}
				case "desktop":
					if !v.Delta.DesktopApprovalPending {
						t.Fatal("lost desktop prompt")
					}
				default:
					t.Fatal("invalid stream continued")
				}
			case *session.Result:
				if v.Accepted || v.Code != "not_available" || kind != "malformed" && kind != "error" && kind != "large" && kind != "unsupported" {
					t.Fatal("unexpected refusal", kind, v)
				}
			default:
				t.Fatal("wrong reply type")
			}
			s := controlRPC(t, c, "refresh", "", protocol.DeviceHello{DeviceID: "phone", Offer: protocol.ClientOffer()}).(*protocol.DeviceSnapshot)
			if kind == "unsupported" && (s.Agents[0].Offer.Has("controls", "session.stream") || a.reads.Load() != 1) {
				t.Fatal("retained a withdrawn grant")
			}
		})
	}
}

func TestFollowCancelBlockedSampleForEveryNewRequest(t *testing.T) {
	for _, kind := range []string{"hello", "send", "read", "disconnect"} {
		t.Run(kind, func(t *testing.T) {
			a := &followRuntime{}
			entered := make(chan struct{})
			released := make(chan error, 1)
			a.read = func(ctx context.Context, q session.Read, n int) (protocol.Payload, error) {
				if n == 2 {
					close(entered)
					<-ctx.Done()
					released <- ctx.Err()
					return nil, ctx.Err()
				}
				return sample(q, "x"), nil
			}
			c, _, done := followPeer(t, a)
			sendFollow(t, c)
			if !receiveFollow(t, c).Body.(*protocol.ReadResult).More {
				t.Fatal("no stream")
			}
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("no speculative read")
			}
			switch kind {
			case "hello":
				offer := protocol.HostOffer([]string{"session.read", "agent.route"})
				controlRPC(t, c, "hello2", "", protocol.DeviceHello{DeviceID: "phone", Offer: offer})
				q := protocol.SessionRead{SessionID: "s", TurnID: "t", Follow: true}
				if r := controlRPC(t, c, "stale", "cc", q).(*session.Result); r.Code != "not_available" || a.reads.Load() != 2 {
					t.Fatal("stale hello grant")
				}
			case "send":
				q := message.Send{Text: "only once", SessionID: "other"}
				if !controlRPC(t, c, "once", "cc", q).(*session.Result).Accepted || controlRPC(t, c, "once", "cc", q).(*session.Result).Code != "duplicate_or_revoked" || a.sends.Load() != 1 {
					t.Fatal("lost or replayed action")
				}
			case "read":
				other := controlRPC(t, c, "new", "cc", protocol.SessionRead{SessionID: "other", TurnID: "other", Step: -1}).(*protocol.ReadResult)
				if other.More || other.SessionID() != "other" || a.reads.Load() != 3 {
					t.Fatal("misrouted read")
				}
			case "disconnect":
				c.NetConn().Close()
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("orphaned reader")
				}
			}
			if err := <-released; err != context.Canceled {
				t.Fatal("control waited for read deadline", err)
			}
		})
	}
}

func TestFollowSilentSamplesAndRevocation(t *testing.T) {
	a := &followRuntime{read: func(_ context.Context, q session.Read, _ int) (protocol.Payload, error) { return sample(q, ""), nil }}
	c, db, done := followPeer(t, a)
	sendFollow(t, c)
	receiveFollow(t, c)
	begin := time.Now()
	r := receiveFollow(t, c).Body.(*protocol.ReadResult)
	if dt := time.Since(begin); !r.More || r.Delta.Text != "" || dt < 130*time.Millisecond || dt > 500*time.Millisecond || a.reads.Load() > 7 {
		t.Fatalf("unbounded empty samples or late heartbeat: %v reads=%d", dt, a.reads.Load())
	}
	db.removed.Store(true)
	n := a.reads.Load()
	select {
	case err := <-done:
		if err != repo.ErrNotFound || a.reads.Load() != n {
			t.Fatal("query after revocation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("did not revalidate before next read")
	}
}

func TestFollowRevokedBetweenReadAndWrite(t *testing.T) {
	for _, cut := range []int{1, 2} {
		t.Run(strconv.Itoa(cut), func(t *testing.T) {
			a := &followRuntime{}
			c, db, done := followPeer(t, a)
			a.read = func(_ context.Context, q session.Read, n int) (protocol.Payload, error) {
				if n == cut {
					db.removed.Store(true)
				}
				return sample(q, "x"), nil
			}
			sendFollow(t, c)
			if cut == 2 {
				receiveFollow(t, c)
			}
			if _, err := security.Read(c); err == nil {
				t.Fatal("revoked frame written")
			}
			if err := <-done; err != repo.ErrNotFound {
				t.Fatal(err)
			}
		})
	}
}
