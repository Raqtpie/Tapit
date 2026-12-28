package cc

import (
	"slices"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Keep below the private bridge's 2 MiB message bound even at six bytes per
// escaped code point. The phone receives a maximum of 8192 per frame.
const maxReplyRunes = 240000
const truncatedReply = "\n\n[Tapit · 回复已截断，请在 Claude Desktop 查看完整内容]"

type replyText struct {
	text                    []rune
	seq, revision, replays  int
	gap, clipped, finalized bool
	highest                 int
	queued                  map[int]deltaRepair
}

// A missing local HTTP reply does not tell the Mod whether its frame
// reached us. A short tail of unacknowledged frames may accompany the
// next delta. Only append contiguous text, with each sequence used once.
type deltaRepair struct {
	Seq       int
	Text      string
	Truncated bool
}

const repairWindow = 8

func (r *replyText) appendReply(v event) bool {
	if r.finalized || v.Seq <= r.seq || !utf8.ValidString(v.Text) ||
		len(v.Repair) > repairWindow || len(v.Repair) >= v.Seq {
		return false
	}
	for i, part := range v.Repair {
		if part.Seq != v.Seq-len(v.Repair)+i || !utf8.ValidString(part.Text) {
			return false
		}
	}
	for _, part := range v.Repair {
		r.acceptDelta(part)
	}
	return r.acceptDelta(deltaRepair{v.Seq, v.Text, v.Truncated})
}

func (r *replyText) acceptDelta(part deltaRepair) bool {
	if part.Seq <= r.seq {
		return false
	}
	if _, duplicate := r.queued[part.Seq]; duplicate {
		return false
	}
	r.highest = max(r.highest, part.Seq)
	if part.Seq != r.seq+1 {
		r.gap = true
		// Bound both the number and size of late packets retained by an
		// engine. An unrepaired hole still needs the final host snapshot.
		if part.Seq-r.seq <= repairWindow && len(part.Text) <= 32<<10 {
			if r.queued == nil {
				r.queued = make(map[int]deltaRepair)
			}
			r.queued[part.Seq] = part
		}
		return true
	}
	for {
		r.seq = part.Seq
		r.appendText(part)
		next, ok := r.queued[r.seq+1]
		if !ok {
			break
		}
		delete(r.queued, next.Seq)
		part = next
	}
	r.gap = r.seq != r.highest
	return true
}

func (r *replyText) appendText(v deltaRepair) {
	if r.clipped {
		return
	}
	for _, c := range v.Text {
		if len(r.text) >= maxReplyRunes {
			r.clipped = true
			return
		}
		r.text = append(r.text, c)
	}
	r.clipped = v.Truncated
}

func (r *replyText) finishReply(v event) {
	if r.finalized {
		return
	}
	r.finalized = true
	r.queued = nil
	if v.Text == "" {
		// Aborted turns may have no final answer, even after visible deltas.
		if r.gap || r.clipped || v.Truncated {
			if len(r.text) == 0 {
				r.revision = newRevision()
			}
			r.text = append(r.text, []rune(truncatedReply)...)
		}
		return
	}
	text := []rune(v.Text)
	if len(text) > maxReplyRunes {
		text = text[:maxReplyRunes:maxReplyRunes]
		v.Truncated = true
	}
	if v.Truncated {
		text = append(text, []rune(truncatedReply)...)
	}
	if r.gap || v.Turn.Snapshot && len(r.text) == 0 || len(text) < len(r.text) || !slices.Equal(r.text, text[:len(r.text)]) {
		// The echoed step is an opaque cursor. Change it for every reader,
		// including disconnected phones, without changing the native turn ID
		// used for stop, approval and continue.
		r.revision = newRevision()
	}
	r.text = text
}

func newRevision() int { return 1<<30 | int(uuid.New().ID()&0x3fffffff) }
