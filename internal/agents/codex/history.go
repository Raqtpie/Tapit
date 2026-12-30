package codex

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"tapit/protocol/session"
)

type item struct {
	stepFields
	ID, Type, Text, Phase, Delivery string
	Questions                       []asyncQuestion
	StartedAtMS                     int64 `json:"startedAtMs"`
	CompletedAtMS                   int64 `json:"completedAtMs"`
	Content                         []struct{ Type, Text string }
	Changes                         []fileChange
	sources                         []imageSource
	inputImages                     []session.InputImage
	generated                       *generatedImage
	output                          []byte
	views                           []imageSource
	process                         *session.Process
	viewOutputs                     []session.Output
}

// ThreadItem is a tagged union. In particular reasoning.content contains
// strings, not UserInput objects. Never retain those strings or let a
// non-message item invalidate the whole page or turn/completed event.
func (i *item) UnmarshalJSON(data []byte) error {
	type plain item
	var wire struct {
		plain
		Content json.RawMessage
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.Type == "userMessage" && len(wire.Content) != 0 {
		if err := (*item)(&wire.plain).decodeUserContent(wire.Content); err != nil {
			return err
		}
	}
	if wire.Type == "imageGeneration" && wire.Status == "completed" {
		var result generatedImage
		if json.Unmarshal(data, &result) == nil && result.Failure == nil {
			wire.generated = &result
		}
	}
	*i = item(wire.plain)
	if i.ID != "" {
		i.views = viewedImages(data, *i)
	}
	return nil
}

type fileChange struct {
	Path, Diff string
	Kind       struct {
		Type          string
		MovePath      *string `json:"move_path"`
		MovePathCamel *string `json:"movePath"`
	}
}

type turn struct {
	ID, Status  string
	Items       []item
	ItemsView   string `json:"itemsView,omitempty"`
	StartedAt   int64  `json:"startedAt"`
	CompletedAt int64  `json:"completedAt"`
	DurationMS  int64  `json:"durationMs"`
}
type selection struct{ model, effort string }

// Fetch only visible user/assistant text. The native cursor goes backwards by
// turns, whereas the mobile cursor counts visible messages in ascending order.
func (c *client) turns(ctx context.Context, id string, limit int, cursor string) (page[turn], error) {
	var r page[turn]
	p := object{"threadId": id, "limit": limit, "itemsView": "full", "sortDirection": "desc", "deferImages": true}
	if cursor != "" {
		p["cursor"] = cursor
	}
	err := c.call(ctx, "thread/turns/list", p, &r)
	return r, err
}
func textEntry(i item, choice selection) (session.Entry, bool) {
	var e session.Entry
	switch i.Type {
	case "userMessage":
		e.Role = "user"
		var parts []string
		for _, v := range i.Content {
			if v.Type == "text" {
				parts = append(parts, v.Text)
			}
		}
		if answers := replies(i); len(answers) > 0 {
			// Each reply has its own original question. The preceding
			// assistant message may belong to a different, later prompt.
			var pairs []string
			for _, a := range answers {
				pairs = append(pairs, a.Question+"\n"+a.Answer)
				e.Replies = append(e.Replies, session.QuestionReply{Question: a.Question, Answer: a.Answer})
			}
			e.Text = strings.Join(pairs, "\n\n")
			if len(e.Replies) > 8 {
				e.Replies = nil
			}
			break
		}
		e.Text, e.InputImages = userEntry(strings.Join(parts, "\n"), i.inputImages)
	case "agentMessage":
		e.Role = "assistant"
		e.Text = i.Text
		e.Model = choice.model
		e.Effort = choice.effort
	default:
		return e, false
	}
	if strings.TrimSpace(e.Text) == "" && len(e.InputImages) == 0 {
		return e, false
	}
	// Avoid retaining the complete backing string (or allocating an equally
	// large rune slice) when a single model message spans several megabytes.
	n := 0
	for offset := range e.Text {
		if n == 8000 {
			e.Text = strings.Clone(e.Text[:offset])
			e.Truncated = true
			e.Replies = nil
			break
		}
		n++
	}
	return e, true
}

// Items provide millisecond precision. Older App Servers only timestamp
// turns in seconds. Never attribute a turn boundary to a progress message
// or to a follow-up input that arrived while the same turn was running.
func turnTimeMS(seconds int64) int64 {
	if seconds < 946684800 || seconds >= 4102444800 {
		return 0
	}
	return seconds * 1000
}

func (t turn) appendHistory(dst []session.Entry, choice selection) []session.Entry {
	firstInput := -1
	for i := range t.Items {
		if t.Items[i].Type == "userMessage" {
			firstInput = i
			break
		}
	}
	seenReply := false
	reply := -1
	for i := len(t.Items) - 1; i >= 0; i-- {
		it := t.Items[i]
		if it.process != nil && it.process.Kind == "view" {
			dst = append(dst, session.Entry{Role: "assistant", Intermediate: true, Process: it.process, Outputs: it.viewOutputs})
			continue
		}
		if len(it.output) != 0 {
			// Desktop places a generated image below the following response.
			// Image-only turns still need their own visible history row.
			if reply < 0 {
				reply = len(dst)
				dst = append(dst, session.Entry{Role: "assistant", Model: choice.model, Effort: choice.effort,
					Intermediate: seenReply || t.Status != "completed", SentAtMS: it.CompletedAtMS})
				seenReply = true
			}
			dst[reply].Outputs = append([]session.Output{{Data: it.output}}, dst[reply].Outputs...)
			continue
		}
		e, ok := textEntry(it, choice)
		if !ok {
			continue
		}
		if e.Role == "user" {
			reply = -1
			if session.ValidMessageTime(it.StartedAtMS) {
				e.SentAtMS = it.StartedAtMS
			} else if session.ValidMessageTime(it.CompletedAtMS) {
				e.SentAtMS = it.CompletedAtMS
			} else if i == firstInput {
				e.SentAtMS = turnTimeMS(t.StartedAt)
			}
		} else {
			reply = len(dst)
			e.Process = it.process
			e.ReplyKey = replyKey(t.ID, it.ID)
			if session.ValidMessageTime(it.CompletedAtMS) {
				e.SentAtMS = it.CompletedAtMS
			}
			e.Intermediate = seenReply || (it.Phase != "" && it.Phase != "final_answer") ||
				(t.Status != "" && t.Status != "completed")
			if !e.Intermediate && t.Status == "completed" {
				if e.SentAtMS == 0 {
					e.SentAtMS = turnTimeMS(t.CompletedAt)
				}
				e.DurationMS = t.DurationMS
			}
			seenReply = true
		}
		dst = append(dst, e)
	}
	return dst
}

func (c *client) History(ctx context.Context, q session.History) (session.Page, error) {
	out := session.Page{SessionID: q.SessionID, Entries: []session.Entry{}}
	if !q.Valid() {
		return out, errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return out, err
	}
	defer unlock()
	// Agent previews are isolated from subscriptions, approvals, and file grants.
	p := c.knownRelation(id)
	preview := p.relation != nil && p.relation.kind == "agent"
	var s *state
	if preview {
		if err := c.checkRelation(ctx, p); err != nil {
			return out, err
		}
		s = p.relation.preview
	} else {
		s, err = c.attach(ctx, id)
		if err != nil {
			return out, err
		}
	}
	if q.Limit == 0 {
		q.Limit = 20
	}
	// Freeze this backwards walk at the time of its first page. A new turn
	// arriving at the top must not shift an older page while the user scrolls.
	walk := s.walks[q.Reader]
	if q.Before == 0 {
		walk = historyWalk{step: 1 << 30, process: q.IncludeProcess}
	} else if q.Before != walk.step || q.IncludeProcess != walk.process {
		return out, errUnavailable
	}
	images := historyImages{client: c, threadID: id, project: s.project, left: maxHistoryImages}
	for _, row := range walk.remaining {
		for _, img := range row.InputImages {
			images.left -= len(img.Data)
		}
		for _, output := range row.Outputs {
			images.left -= len(output.Data)
		}
	}
	size := 0
	for {
		if len(out.Entries) >= q.Limit {
			out.More = len(walk.remaining) > 0 || !walk.finished
			break
		}
		if len(walk.remaining) == 0 {
			if walk.finished {
				break
			}
			// Full turns carry tool results and unabridged replies. Batching
			// several of them can exceed the shared socket's frame limit
			// before the much smaller mobile page is even assembled. The
			// host's summary view also omits visible commentary.
			r, err := c.turns(ctx, id, 1, walk.cursor)
			if err != nil {
				return out, err
			}
			if r.NextCursor != "" && walk.cursor == r.NextCursor {
				return out, errUnavailable
			}
			walk.finished = r.NextCursor == ""
			walk.cursor = r.NextCursor
			for _, t := range r.Data {
				c.mu.Lock()
				choice := s.choices[t.ID]
				c.mu.Unlock()
				if !preview {
					images.load(ctx, t)
				}
				if !preview && q.IncludeProcess {
					images.processTurn(ctx, t)
				}
				walk.remaining = t.appendHistory(walk.remaining, choice)
			}
			continue
		}
		e := walk.remaining[0]
		if !q.IncludeReplies {
			e.Replies = nil
		}
		raw, _ := json.Marshal(e)
		// Keep the readable pairs even when the structured representation
		// would exceed a page by itself. Never strand a pagination cursor.
		if len(raw) > 58000 && len(e.Replies) > 0 {
			e.Replies = nil
			raw, _ = json.Marshal(e)
		}
		if size+len(raw) > 58000 {
			out.More = true
			break
		}
		size += len(raw)
		walk.remaining = walk.remaining[1:]
		walk.step--
		e.Step = walk.step
		out.Entries = append(out.Entries, e)
	}
	for i, j := 0, len(out.Entries)-1; i < j; i, j = i+1, j-1 {
		out.Entries[i], out.Entries[j] = out.Entries[j], out.Entries[i]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if preview && c.relations[id].relation != p.relation || !preview && c.states[id] != s {
		return session.Page{}, errUnavailable
	}
	if out.More {
		// Drop references to images already delivered on this page.
		walk.remaining = slices.Clone(walk.remaining)
		s.walks[q.Reader] = walk
	} else {
		delete(s.walks, q.Reader)
	}
	return out, nil
}

type historyWalk struct {
	process   bool
	step      int
	remaining []session.Entry
	cursor    string
	finished  bool
}
