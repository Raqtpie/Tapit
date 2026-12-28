//go:build !windows

package cc

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

// In-memory Mod. No listener and no wake command.
type historyFixture struct {
	t *testing.T
	b *bridge
	v event
}

type historyResult struct {
	page session.Page
	err  error
}

func newHistoryFixture(t *testing.T) *historyFixture {
	t.Helper()
	self := session.Info{ID: chatID, Project: "project", Title: "test"}
	b := &bridge{cfg: settings{Projects: []project{{ID: self.Project}}}, engines: map[string]*engine{}, index: map[string]session.Info{}}
	v := event{Self: &self, ID: self.ID, SID: "original", Project: self.Project, peerPID: 42}
	if b.handle("/poll", v) == nil {
		t.Fatal("missing heartbeat")
	}
	return &historyFixture{t, b, v}
}

func (f *historyFixture) read(ctx context.Context, before, limit int) <-chan historyResult {
	ch := make(chan historyResult, 1)
	go func() {
		p, err := f.b.History(ctx, session.History{SessionID: chatID, Before: before, Limit: limit})
		ch <- historyResult{p, err}
	}()
	synctest.Wait()
	return ch
}

func (f *historyFixture) take(op string) command {
	f.t.Helper()
	f.b.mu.Lock()
	defer f.b.mu.Unlock()
	c, ok := f.b.handle("/poll", f.v).(command)
	if !ok || c.Op != op || c.SID != f.v.SID {
		f.t.Fatal("missing expected dispatch", op)
	}
	return c
}

func (f *historyFixture) finish(c command, p *session.Page) {
	f.t.Helper()
	v := f.v
	v.Key, v.OK, v.Page = c.Key, true, p
	f.b.mu.Lock()
	got := f.b.handle("/ack", v)
	f.b.mu.Unlock()
	if got == nil {
		f.t.Fatal("acknowledgement rejected")
	}
	synctest.Wait()
}

func TestHistorySlotIndependentPages(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newHistoryFixture(t)
		a := f.read(t.Context(), 0, 20)
		first := f.take("history")
		b := f.read(t.Context(), 5, 3)
		select {
		case <-b:
			t.Fatal("parallel read failed while first page was pending")
		default:
		}
		source := session.Page{SessionID: chatID, Entries: []session.Entry{
			{Step: 3, Role: "user", Text: "<system-reminder>notice</system-reminder>"},
			{Step: 4, Role: "assistant", Text: "reply", SentAtMS: 1740000000000},
		}}
		f.finish(first, &source)
		second := f.take("history")
		if first.Key == second.Key || second.Limit != 3 || second.Before != 5 {
			t.Fatal("read reused first request")
		}
		// Reuse the same source in this fixture to ensure filtering and
		// per-device timing projection never change another reader's page.
		f.finish(second, &source)
		r1, r2 := <-a, <-b
		if r1.err != nil || r2.err != nil || len(r1.page.Entries) != 1 || len(r2.page.Entries) != 1 {
			t.Fatal("independent reads failed", r1.err, r2.err)
		}
		r1.page.PrepareTiming(false)
		if r2.page.Entries[0].SentAtMS == 0 || source.Entries[0].Step != 3 {
			t.Fatal("history buffers shared")
		}
	})
}

func TestHistorySlotReadsDuringWriteButNeverQueuesWrites(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newHistoryFixture(t)
		write := message.Send{SessionID: chatID, Text: "synthetic"}
		result := make(chan error, 1)
		go func() { result <- f.b.Send(t.Context(), write) }()
		synctest.Wait()
		send := f.take("send")
		read := f.read(t.Context(), 0, 20)
		if err := f.b.Send(t.Context(), write); !errors.Is(err, agents.ErrTurnBusy) {
			t.Fatal("write did not fail fast", err)
		}
		history := f.take("history")
		f.finish(send, nil)
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		f.finish(history, &session.Page{SessionID: chatID, Entries: []session.Entry{}})
		if r := <-read; r.err != nil {
			t.Fatal(r.err)
		}
		if _, ok := f.b.handle("/poll", f.v).(command); ok {
			t.Fatal("unexpected write replay")
		}
	})
}

func TestHistorySlotAllowsStopAndAnswer(t *testing.T) {
	for _, op := range []string{"stop", "answer"} {
		for _, pending := range []bool{true, false} {
			t.Run(op, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					f := newHistoryFixture(t)
					f.v.Turn = &turn{TID: "turn", State: "running"}
					var answer question.Answer
					if op == "answer" {
						f.v.Question = &questionReport{DraftID: new(string), TID: "turn", Call: "question", Token: "1", Questions: []question.Question{
							{ID: "q0", Question: "Color?", Options: []question.Option{{Label: "Blue"}, {Label: "Gold"}}},
						}}
					}
					f.b.handle("/poll", f.v)
					if op == "answer" {
						a := f.b.engines[chatID].question
						if a == nil {
							t.Fatal("missing question")
						}
						answer = question.Answer{Ref: a.req.Ref, Answers: []question.Response{{ID: "q0", Selected: []int{1}}}}
					}
					read := f.read(t.Context(), 0, 20)
					var history command
					if !pending {
						history = f.take("history")
					}
					out := make(chan error, 1)
					go func() {
						if op == "answer" {
							out <- f.b.Answer(t.Context(), answer)
							return
						}
						out <- f.b.Stop(t.Context(), session.Stop{Target: session.Target{SessionID: chatID, TurnID: "turn"}})
					}()
					synctest.Wait()
					write := f.take(op)
					if pending {
						// An undispatched history command yields to a write.
						history = f.take("history")
					}
					f.finish(write, nil)
					if err := <-out; err != nil {
						t.Fatal(err)
					}
					f.finish(history, &session.Page{SessionID: chatID, Entries: []session.Entry{}})
					if r := <-read; r.err != nil {
						t.Fatal(r.err)
					}
				})
			})
		}
	}
}

func TestHistorySlotAbandon(t *testing.T) {
	for _, cause := range []string{"cancel", "deadline", "stop", "new-binding", "removed-project", "new-process"} {
		t.Run(cause, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newHistoryFixture(t)
				owner := f.read(t.Context(), 0, 20)
				job := f.take("history")
				ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
				defer cancel()
				waiter := f.read(ctx, 0, 20)
				e := f.b.engines[chatID]
				f.b.mu.Lock()
				switch cause {
				case "cancel":
					cancel()
				case "stop":
					f.b.stopped = true
					e.clear()
				case "new-binding":
					e.clear()
					f.b.engines[chatID] = &engine{sid: "replacement", project: e.project, seen: time.Now()}
				case "removed-project":
					delete(f.b.index, chatID)
				case "new-process":
					e.native.pid = f.v.peerPID
					v := f.v
					v.peerPID++
					v.Turn = &turn{TID: "new", State: "running"}
					f.b.handle("/turn", v)
				}
				f.b.mu.Unlock()
				if cause == "deadline" {
					time.Sleep(101 * time.Millisecond)
				}
				if cause == "removed-project" || cause == "deadline" || cause == "cancel" {
					f.finish(job, &session.Page{SessionID: chatID, Entries: []session.Entry{}})
				}
				synctest.Wait()
				select {
				case got := <-waiter:
					if got.err == nil {
						t.Fatal("stale read allowed")
					}
				default:
					t.Fatal("waiter not released")
				}
				if got := <-owner; (cause == "deadline" || cause == "cancel") && got.err != nil {
					t.Fatal("cancellation propagated to owner")
				}
				if e.job != nil || e.history != nil {
					t.Fatal("request left pending")
				}
			})
		})
	}
}

func TestHistorySlotSingleDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newHistoryFixture(t)
		owner := f.read(t.Context(), 0, 20)
		command := f.take("history")
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		start := time.Now()
		waiter := f.read(ctx, 0, 20)
		time.Sleep(3 * time.Second)
		f.finish(command, &session.Page{SessionID: chatID, Entries: []session.Entry{}})
		if (<-owner).err != nil {
			t.Fatal("first read failed")
		}
		f.take("history")
		if reply := <-waiter; reply.err == nil || time.Since(start) != commandTimeout {
			t.Fatal("wait granted a second timeout", time.Since(start))
		}
	})
}

func TestHistorySlotCancelledOwnerAndLateReply(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newHistoryFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		first := f.read(ctx, 0, 20)
		old := f.take("history")
		second := f.read(t.Context(), 20, 5)
		third := f.read(t.Context(), 30, 5)
		cancel()
		synctest.Wait()
		if reply := <-first; reply.err == nil {
			t.Fatal("cancelled owner returned a page")
		}
		next := f.take("history")
		stale := f.v
		stale.Key, stale.OK, stale.Page = old.Key, true, &session.Page{SessionID: chatID, Entries: []session.Entry{}}
		f.b.mu.Lock()
		late := f.b.handle("/ack", stale)
		f.b.mu.Unlock()
		if late != nil {
			t.Fatal("cancelled owner's late reply accepted")
		}
		// No ordering contract between the readers. Give one a page for a
		// different chat and ensure the other still validates its own result.
		f.finish(next, &session.Page{SessionID: otherID, Entries: []session.Entry{}})
		last := f.take("history")
		f.finish(last, &session.Page{SessionID: chatID, Entries: []session.Entry{{Role: "assistant", Step: 4, Text: "last"}}})
		results := map[int]historyResult{20: <-second, 30: <-third}
		if next.Before == last.Before || results[next.Before].err == nil || results[last.Before].err != nil || len(results[last.Before].page.Entries) != 1 {
			t.Fatal("a malformed page leaked between readers")
		}
	})
}
