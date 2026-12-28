package daemon

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/session"
	"testing"
)

type historyAdapter struct {
	agents.Adapter
	rows []session.Entry
}

func (a historyAdapter) Name() string { return "codex" }
func (a historyAdapter) Open(context.Context) (agents.Runtime, error) {
	return historyRuntime{rows: a.rows}, nil
}

type historyRuntime struct {
	agents.Runtime
	rows []session.Entry
}

func (historyRuntime) Close() error           { return nil }
func (historyRuntime) Capabilities() []string { return []string{"session.history"} }
func (a historyRuntime) History(_ context.Context, h session.History) (session.Page, error) {
	return session.Page{SessionID: h.SessionID, Entries: a.rows}, nil
}

func TestHistoryTimingRequiresNegotiation(t *testing.T) {
	shared := []session.Entry{{Step: 1, Role: "user", Text: "a", SentAtMS: 1798186131000, DurationMS: 137}, {Step: 2, Role: "assistant", Text: "b", SentAtMS: 1798186135000, DurationMS: 4098}, {Step: 3, Role: "assistant", Text: "c", SentAtMS: 1798186135, DurationMS: 1000000000}}
	reg := agents.Registry{historyAdapter{rows: shared}}
	if !slices.Contains(snapshot(t.Context(), reg).Agents[0].Capabilities, "session.timing") {
		t.Fatal("missing capability")
	}
	for _, enabled := range []bool{false, true, false} {
		caps := []string{"session.history"}
		if enabled {
			caps = append(caps, "session.timing")
		}
		f := negotiatedRequest(t, "test", "codex", protocol.SessionHistory{SessionID: "codex:test"}, caps...)
		body := deviceReply(t.Context(), nil, repo.Link{}, f, reg)
		out, e := (protocol.Frame{ID: "answer", ReplyTo: f.ID, Body: body}).Encode()
		if e != nil {
			t.Fatal(e)
		}
		if bytes.Contains(out, []byte("sent_at_ms")) != enabled || bytes.Contains(out, []byte("duration_ms")) != enabled {
			t.Fatalf("wrong format for timing=%v: %s", enabled, out)
		}
		reply, e := protocol.Decode(out)
		if e != nil {
			t.Fatal(e)
		}
		rows := reply.Body.(*session.Page).Entries
		if len(rows) != 3 || rows[0].DurationMS != 0 || rows[2].DurationMS != 0 || rows[2].SentAtMS != 0 {
			t.Fatal(rows)
		}
		if enabled && (rows[0].SentAtMS != shared[0].SentAtMS || !reflect.DeepEqual(rows[1], shared[1])) {
			t.Fatal(rows)
		}
	}
	if shared[0].SentAtMS == 0 || shared[0].DurationMS == 0 {
		t.Fatal("modifying cached history")
	}
}
