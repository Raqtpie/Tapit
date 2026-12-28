package cc

import (
	"net/http"
	"strconv"

	"tapit/protocol/session"
)

// The private Mod bridge is capped at 2 MiB per JSON request. A base64
// chunk occupies at most 1.5 MiB. Nothing is written to disk or retained
// beyond the matching history read.
const (
	historyImageChunkBytes = 1152 << 10
	historyImageLimit      = 16 << 20
	historyPageLimit       = 32 << 20
)

type historyImageChunk struct {
	Step, Sequence, Offset, Size int
	Media                        string
	Data                         []byte
}

type historyImages struct {
	next, total int
	partial     *historyImageChunk
	ready       map[int][]session.InputImage
}

func historyImageExtension(media string) string {
	switch media {
	case "image/jpeg":
		return "jpg"
	case "image/gif":
		return "gif"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	}
	return ""
}

// Called with b.mu held. Only a live, dispatched history slot may receive
// ordered chunks. A file-access check uses a separate command on the same
// slot and must never acquire a transcript.
func (b *bridge) receiveHistoryImage(e *engine, v event) any {
	r, c := e.history, v.InputImage
	if r == nil || !r.taken || r.Op != "history" || !r.InputImages || r.Key != v.Key || c == nil ||
		r.ID != v.ID || r.SID != v.SID || b.live(v.ID) != e ||
		c.Step < 0 || c.Step >= 4096 || r.Before > 0 && c.Step >= r.Before ||
		c.Size <= 0 || c.Size > historyImageLimit || c.Offset < 0 || c.Offset >= c.Size ||
		len(c.Data) != min(historyImageChunkBytes, c.Size-c.Offset) {
		return nil
	}
	images := &r.images
	ext := historyImageExtension(c.Media)
	if ext == "" || c.Sequence != images.next || images.total+c.Size > historyPageLimit {
		return nil
	}
	if c.Offset == 0 {
		if images.partial != nil || http.DetectContentType(c.Data) != c.Media {
			return nil
		}
		image := *c
		if len(c.Data) < c.Size {
			image.Data = make([]byte, len(c.Data), c.Size)
			copy(image.Data, c.Data)
		}
		images.partial = &image
	} else {
		p := images.partial
		if p == nil || p.Step != c.Step || p.Size != c.Size || p.Media != c.Media || len(p.Data) != c.Offset {
			return nil
		}
		p.Data = append(p.Data, c.Data...)
	}
	done := len(images.partial.Data) == c.Size
	if done {
		if images.ready == nil {
			images.ready = make(map[int][]session.InputImage)
		}
		items := images.ready[c.Step]
		name := "image-" + strconv.Itoa(len(items)+1) + "." + ext
		images.ready[c.Step] = append(items, session.InputImage{Name: name, Data: images.partial.Data})
		images.partial = nil
		images.next++
		images.total += c.Size
	}
	return map[string]bool{"accepted": true, "complete": done}
}
