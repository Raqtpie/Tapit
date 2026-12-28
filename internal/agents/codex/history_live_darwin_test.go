package codex

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Stream two progress rows and one final reply, pausing exactly after the
// fourteenth delta for a second independent adapter to attach. Larger tests
// use one completed message per turn to exercise the native frame limit.
type historyModel struct {
	seq           atomic.Int32
	size          int
	pause, resume chan struct{}
}

func (m *historyModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" || r.URL.Path != "/v1/responses" {
		http.NotFound(w, r)
		return
	}
	_, _ = io.Copy(io.Discard, r.Body)
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(kind string, fields object) {
		fields["type"] = kind
		raw, _ := json.Marshal(fields)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw)
		w.(http.Flusher).Flush()
	}
	seq := m.seq.Add(1)
	id := fmt.Sprintf("r%d", seq)
	send("response.created", object{"response": object{"id": id, "status": "in_progress"}})
	var out []object
	answer := func(phase string, parts []string) {
		index := len(out)
		x := object{"type": "message", "id": fmt.Sprintf("%s-%d", id, index), "role": "assistant", "phase": phase, "content": []object{}}
		send("response.output_item.added", object{"item": x, "output_index": index})
		if m.pause != nil {
			for i, part := range parts {
				send("response.output_text.delta", object{"item_id": x["id"], "output_index": index, "content_index": 0, "delta": part})
				if i == 13 {
					close(m.pause)
					select {
					case <-m.resume:
					case <-r.Context().Done():
						return
					}
				}
			}
		}
		x["content"] = []object{{"type": "output_text", "text": strings.Join(parts, "")}}
		send("response.output_item.done", object{"item": x, "output_index": index})
		out = append(out, x)
	}
	if m.pause != nil {
		answer("commentary", []string{"First note."})
		answer("commentary", []string{"Second note."})
		answer("final_answer", historyParts())
	} else {
		answer("final_answer", []string{fmt.Sprintf("R%03d", seq) + strings.Repeat("A", m.size)})
	}
	send("response.completed", object{"response": object{"id": id, "status": "completed", "output": out}})
}

func historyParts() []string {
	parts := make([]string, 22)
	for i := range parts {
		parts[i] = fmt.Sprintf("%02d ", i+1)
	}
	return parts
}

func TestIsolatedCodexHistoryRejoin(t *testing.T) {
	model := &historyModel{pause: make(chan struct{}), resume: make(chan struct{})}
	ctx, c := isolatedTurnServer(t, "TAPIT_CODEX_HISTORY_CLI", readOnlyProfile, model)
	info, e := c.Start(ctx, session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: "Seed"})
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-model.pause:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	read := func(client *client, q session.Read) message.Delta {
		t.Helper()
		body, err := client.Read(ctx, q)
		d, ok := body.(message.Delta)
		if err != nil || !ok {
			t.Fatal("live read", err)
		}
		return d
	}
	q := session.Read{SessionID: info.ID, Step: -1}
	wantPrefix := strings.Join(historyParts()[:14], "")
	for end := time.Now().Add(4 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if d := read(c, q); d.Text == wantPrefix && !d.Final {
			break
		}
		if time.Now().After(end) {
			t.Fatal("initial prefix missing")
		}
	}
	joined, err := dial(ctx, c.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer joined.shutdown()
	// The ordinary history may have no in-flight assistant item yet.
	for _, client := range []*client{c, joined} {
		page, err := client.History(ctx, session.History{SessionID: info.ID, Reader: "a"})
		if err != nil || !page.Valid() || len(page.Entries) == 0 || page.Entries[0].Text != "Seed" {
			t.Fatal("active history unavailable", err)
		}
	}
	first := read(joined, q)
	if first.Text != wantPrefix || first.Final {
		t.Fatal("reconnection missed the first 14 frames")
	}
	q.TurnID, q.Step, q.Offset = first.TurnID, first.Step, first.Offset
	close(model.resume)
	live := first.Text
	for until := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		d := read(joined, q)
		if d.TurnID != first.TurnID || time.Now().After(until) {
			t.Fatal("unexpected turn or timeout")
		}
		if d.Reset {
			live = ""
		}
		live += d.Text
		q.Step, q.Offset = d.Step, d.Offset
		if d.Final {
			break
		}
	}
	if live != strings.Join(historyParts(), "") {
		t.Fatal("rejoined stream diverged")
	}
	for _, client := range []*client{joined, c} {
		page, err := client.History(ctx, session.History{SessionID: info.ID, Reader: "a"})
		if err != nil || !page.Valid() || len(page.Entries) != 4 || page.Entries[1].Text != "First note." || page.Entries[2].Text != "Second note." || page.Entries[3].Text != live {
			t.Fatal("commentary or final text mismatch", err)
		}
		d := read(client, session.Read{SessionID: info.ID, Step: -1})
		if !d.Final || d.Text != live {
			t.Fatal("live row not aligned with history")
		}
	}
	t.Log("rejoined after frame 14 with the complete prefix; both subscribers saw 2 commentary rows and the same 22-frame final reply")
}

func TestIsolatedCodexHistoryPages(t *testing.T) {
	for _, test := range []struct {
		name          string
		rounds, bytes int
	}{
		{"interleaved", 28, 0},
		{"combined_over_16MiB", 4, 4300000},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, c := isolatedTurnServerWithin(t, "TAPIT_CODEX_HISTORY_CLI", readOnlyProfile, &historyModel{size: test.bytes}, 100*time.Second)
			var sid string
			var expected []string
			send := func(n int) {
				t.Helper()
				prompt := fmt.Sprintf("Q%03d", n)
				if n == 1 {
					s, e := c.Start(ctx, session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: prompt})
					if e != nil {
						t.Fatal(e)
					}
					sid = s.ID
				} else if e := c.Send(ctx, message.Send{SessionID: sid, Text: prompt}); e != nil {
					t.Fatal(e)
				}
				for end := time.Now().Add(12 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					c.mu.Lock()
					s := c.states[nativeID(sid)]
					done, text := s.status == "completed", s.text
					c.mu.Unlock()
					if done {
						// Compaction can issue an additional model call. Use the
						// observed final reply for this turn, not the HTTP ordinal.
						if !strings.HasPrefix(text, "R") || len(text) != 4+test.bytes {
							t.Fatal("wrong completed reply", n)
						}
						expected = append(expected, strings.Clone(text[:min(8000, len(text))]))
						return
					}
					if time.Now().After(end) {
						t.Fatal("turn did not finish")
					}
				}
			}
			for n := 1; n <= test.rounds; n++ {
				send(n)
			}
			page := func(reader string, before, limit int) session.Page {
				t.Helper()
				p, e := c.History(ctx, session.History{SessionID: sid, Reader: reader, Before: before, Limit: limit})
				if e != nil || !p.Valid() || len(p.Entries) == 0 || !c.connected() {
					t.Fatal("history unavailable", e)
				}
				if raw, e := (protocol.Frame{ID: "page", Body: p}).Encode(); e != nil || len(raw) > 60000 {
					t.Fatal("unexpected page size", e)
				}
				return p
			}
			first, second := page("one", 0, 20), page("two", 0, 7)
			if test.bytes == 0 {
				send(test.rounds + 1)
			}
			for reader, p := range map[string]session.Page{"one": first, "two": second} {
				rows := p.Entries
				for p.More {
					p = page(reader, rows[0].Step, 20)
					rows = append(p.Entries, rows...)
				}
				if len(rows) != test.rounds*2 {
					t.Fatal("history shifted with a later turn", reader, len(rows))
				}
				for n := 1; n <= test.rounds; n++ {
					u, a := rows[2*n-2], rows[2*n-1]
					if u.Text != fmt.Sprintf("Q%03d", n) || a.Text != expected[n-1] || a.Truncated != (test.bytes > 7996) || a.Step != u.Step+1 {
						t.Fatalf("misordered or incorrectly truncated row reader=%s n=%d user=%.8q answer=%.8q len=%d truncated=%t steps=%d/%d", reader, n, u.Text, a.Text, len(a.Text), a.Truncated, u.Step, a.Step)
					}
				}
			}
			t.Logf("both readers got all %d rows, socket still connected", test.rounds*2)
		})
	}
}
