package codex

import (
	"strings"
	"unicode/utf8"
)

func replyKey(turn, item string) string {
	if turn == "" || item == "" {
		return ""
	}
	return stepKey(turn + "\x00" + item)
}

type replyMark struct{ turn, item, text string }

func lastVisibleReply(items []item) (item, bool) {
	for i := len(items) - 1; i >= 0; i-- {
		x := items[i]
		if x.Type == "agentMessage" && !x.asyncQuestion() && x.Text != "" {
			return x, true
		}
	}
	return item{}, false
}

// The live cursor represents just the latest assistant message. Earlier
// commentary belongs to its own history row. Complete host text can repair
// missing deltas even when the item ID (or the length) did not change.
func (s *state) replaceReply(i item, complete bool) {
	if !complete && s.item == i.ID && s.text != "" {
		return
	}
	if s.text != "" && (s.item != i.ID || !strings.HasPrefix(i.Text, s.text)) {
		s.replyRevision++
		s.position = replyPosition{}
	}
	s.item, s.text, s.replyComplete = i.ID, i.Text, complete
}

func (s *state) appendReply(id, text string) {
	if id == "" || text == "" {
		return
	}
	if s.item != id {
		if s.text != "" {
			s.replyRevision++
			s.position = replyPosition{}
		}
		s.item, s.text, s.replyComplete = id, "", false
	}
	if !s.replyComplete && len(s.text)+len(text) <= 512<<10 {
		s.text += text
	}
}

// During a live turn the persisted turns/list can omit an in-flight answer.
// Only resume contains the already generated prefix. Deltas received after
// the resume reply can arrive while it is being decoded, so preserve them
// by wire position, never by guessing how much repeated text overlaps.
func (s *state) restoreActiveReply(page page[turn], mark replyMark) {
	if !s.replaying || s.replyComplete || len(page.Data) == 0 {
		return
	}
	t := page.Data[0]
	if t.ID == "" || t.Status != "inProgress" || s.turnID != "" && (s.turnID != t.ID || s.status != "running") {
		return
	}
	i, ok := lastVisibleReply(t.Items)
	if !ok || i.ID == "" || i.CompletedAtMS != 0 || s.item != "" && s.item != i.ID {
		return
	}
	if s.turnID == "" {
		s.syncTurn(turn{ID: t.ID, Status: "inProgress"})
	}
	tail := s.text
	if mark.turn == t.ID && mark.item == i.ID {
		if !strings.HasPrefix(tail, mark.text) || !strings.HasSuffix(i.Text, mark.text) {
			return
		}
		tail = tail[len(mark.text):]
	}
	s.item, s.text = i.ID, i.Text+tail
	s.position = replyPosition{}
}

// The mobile offset counts Unicode code points. Cache only the last known
// byte boundary, not an entire []rune copy on every poll. A second device
// with a different cursor can seek independently, including backwards.
type replyPosition struct{ bytes, runes int }

func (p *replyPosition) chunk(text string, from int, reset bool) (string, bool) {
	if reset || from > len(text) {
		from, reset = 0, true
	}
	if from < p.runes {
		*p = replyPosition{}
	}
	seek := func(target int) {
		for p.runes < target && p.bytes < len(text) {
			_, n := utf8.DecodeRuneInString(text[p.bytes:])
			p.bytes += n
			p.runes++
		}
	}
	seek(from)
	if p.runes != from {
		*p = replyPosition{}
		reset = true
	}
	start := p.bytes
	seek(p.runes + 8192)
	return text[start:p.bytes], reset
}
