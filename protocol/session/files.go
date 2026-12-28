package session

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"tapit/protocol/textsafe"
)

// InputImage is an image already supplied by the user to the host. It never
// contains a path to open on request from the phone.
type InputImage struct {
	Name string `json:"-"`
	Data []byte `json:"-"`
}

// Output holds either an encoded raster image or a standalone HTML/SVG
// widget. Neither form grants permission to open a path on the host.
type Output struct {
	Data   []byte
	Widget bool
}

var inputImageURI = regexp.MustCompile(`^tapit-image:///image-[0-9]+\.(jpg|png|webp|gif)$`)

func (r Reference) InputImage() bool { return inputImageURI.MatchString(r.URI) }

// A handle belongs to one authenticated control stream. URIs are display
// metadata from assistant Markdown or synthesized image references.
type Reference struct {
	ID  string `json:"id"`
	URI string `json:"uri"`
}

func fieldOK(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, textsafe.Unsafe)
}
func (r Reference) Valid() bool { return fieldOK(r.ID, 64) && fieldOK(r.URI, 4096) }

type FileRead struct {
	SessionID string `json:"session_id"`
	Ref       string `json:"ref"`
	Offset    int64  `json:"offset"`
	Version   string `json:"version,omitempty"`
}

func (FileRead) Kind() string { return "session.file.read" }
func (r FileRead) Valid() bool {
	return fieldOK(r.SessionID, 1024) && fieldOK(r.Ref, 64) && r.Offset >= 0 && r.Offset < 1<<53 && ((r.Offset == 0 && r.Version == "") || (r.Offset > 0 && fieldOK(r.Version, 64)))
}

const (
	BlockSize       = 128 << 10
	StreamChunkSize = 240 << 10
	StreamBatchSize = 2 << 20
)

type FileBlock struct {
	SessionID string `json:"session_id"`
	Ref       string `json:"ref"`
	Offset    int64  `json:"offset"`
	Version   string `json:"version"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Data      []byte `json:"data"`
}

func (FileBlock) Kind() string { return "session.file.block" }
func (b FileBlock) Valid() bool {
	return fieldOK(b.SessionID, 1024) && fieldOK(b.Ref, 64) && fieldOK(b.Version, 64) && fieldOK(b.Name, 1024) && b.Name != "." && b.Name != ".." && !strings.ContainsAny(b.Name, "/\\:") && b.Size >= 0 && b.Size < 1<<53 && b.Offset >= 0 && (b.Offset < b.Size || b.Size == 0 && b.Offset == 0) && b.Data != nil && int64(len(b.Data)) == min(int64(BlockSize), b.Size-b.Offset)
}
func (r FileRead) Matches(b FileBlock) bool {
	return b.Valid() && r.SessionID == b.SessionID && r.Ref == b.Ref && r.Offset == b.Offset && (r.Offset == 0 || r.Version == b.Version)
}

type FileStream struct {
	SessionID string `json:"session_id"`
	Ref       string `json:"ref"`
	Offset    int64  `json:"offset"`
	Version   string `json:"version,omitempty"`
	Limit     int64  `json:"limit,omitempty"`
}

func (FileStream) Kind() string { return "session.file.stream" }
func (r FileStream) Valid() bool {
	return fieldOK(r.SessionID, 1024) && fieldOK(r.Ref, 64) && r.Offset >= 0 && r.Offset < 1<<53 &&
		((r.Offset == 0 && r.Version == "") || (r.Offset > 0 && fieldOK(r.Version, 64))) &&
		r.Limit >= 0 && r.Limit <= StreamBatchSize
}

type FileStreamHead struct {
	SessionID string `json:"session_id"`
	Ref       string `json:"ref"`
	Offset    int64  `json:"offset"`
	Version   string `json:"version"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Length    int64  `json:"length"`
}

func (FileStreamHead) Kind() string { return "session.file.stream.head" }
func (h FileStreamHead) Valid() bool {
	return fieldOK(h.SessionID, 1024) && fieldOK(h.Ref, 64) && fieldOK(h.Version, 64) &&
		fieldOK(h.Name, 1024) && h.Name != "." && h.Name != ".." && !strings.ContainsAny(h.Name, "/\\:") &&
		h.Size >= 0 && h.Size < 1<<53 && h.Offset >= 0 &&
		(h.Offset < h.Size || h.Size == 0 && h.Offset == 0) &&
		h.Length >= 0 && h.Length <= StreamBatchSize && h.Offset+h.Length <= h.Size &&
		(h.Length > 0 || h.Size == 0 && h.Offset == 0)
}
func (r FileStream) Matches(h FileStreamHead) bool {
	limit := r.Limit
	if limit == 0 {
		limit = StreamBatchSize
	}
	return h.Valid() && r.SessionID == h.SessionID && r.Ref == h.Ref && r.Offset == h.Offset &&
		(r.Offset == 0 || r.Version == h.Version) && h.Length == min(limit, h.Size-r.Offset)
}
