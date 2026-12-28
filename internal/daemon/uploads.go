package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"tapit/internal/platform/fsutil"
	"tapit/protocol"
	"tapit/protocol/attachment"
	"tapit/protocol/session"
)

const uploadIdle = 10 * time.Minute
const attachmentHeading = attachment.Heading

func uploadAgent(name string) bool { return name == "codex" || name == "cc" || name == "agy" }

func uploadCommand(project string) string {
	if project != "" {
		return "session.start"
	}
	return "message.send"
}

func uploadReceipt(ok bool) session.Result {
	if !ok {
		return session.Result{Code: "not_available"}
	}
	return session.Result{Accepted: true, Code: "submitted"}
}

// A table belongs to exactly one authenticated TLS connection. Pending IDs
// never survive a reconnect and never identify files by their supplied names.
type uploadTable struct {
	files map[string]*incomingFile
	seen  map[string]bool
}

type incomingFile struct {
	spec    protocol.AttachmentBegin
	agent   string
	expires time.Time
	cache   cachedUpload
	fd      *os.File
	written int64
	digest  hash.Hash
	sealed  fsutil.FileIdentity
	image   string
}

func (t *uploadTable) begin(agent string, q protocol.AttachmentBegin) bool {
	if !q.Valid() || t.seen[q.AttachmentID] || len(t.files) >= protocol.MaxAttachments {
		return false
	}
	size := q.Size
	for _, u := range t.files {
		size += u.spec.Size
	}
	if size > protocol.MaxUploadBytes {
		return false
	}
	cache, f := newUpload(q.Name)
	if f == nil {
		return false
	}
	if t.files == nil {
		t.files = make(map[string]*incomingFile)
		t.seen = make(map[string]bool)
	}
	t.files[q.AttachmentID] = &incomingFile{
		spec: q, agent: agent, cache: cache, fd: f, expires: time.Now().Add(uploadIdle), digest: sha256.New(),
	}
	t.seen[q.AttachmentID] = true
	return true
}

func (t *uploadTable) chunk(agent string, q protocol.AttachmentChunk) bool {
	u := t.files[q.AttachmentID]
	if u == nil || u.agent != agent || u.fd == nil || !u.spec.Accepts(q, u.written) {
		return false
	}
	if n, err := u.fd.Write(q.Data); err != nil || n != len(q.Data) {
		t.drop(u)
		return false
	}
	u.digest.Write(q.Data)
	u.written += int64(len(q.Data))
	// Earlier files in a multi-file message are still needed during later uploads.
	until := time.Now().Add(uploadIdle)
	for _, item := range t.files {
		if item.agent == agent && item.spec.SessionID == q.SessionID && item.spec.Project == q.Project {
			item.expires = until
		}
	}
	if q.Final {
		err := u.fd.Close()
		u.fd = nil
		id, ok := fileIdentity(u.cache.path)
		if err != nil || !ok || id.ID() != u.cache.id || id.Size != u.spec.Size ||
			!strings.EqualFold(hex.EncodeToString(u.digest.Sum(nil)), u.spec.SHA256) {
			t.drop(u)
			return false
		}
		u.sealed = id
	}
	return true
}

func (t *uploadTable) cancel(agent string, q protocol.AttachmentCancel) bool {
	u := t.files[q.AttachmentID]
	if u == nil || u.agent != agent || u.spec.SessionID != q.SessionID || u.spec.Project != q.Project {
		return false
	}
	t.drop(u)
	return true
}

func (t *uploadTable) drop(u *incomingFile) {
	delete(t.files, u.spec.AttachmentID)
	if u.fd != nil {
		_ = u.fd.Close()
	}
	u.cache.remove()
}

func (t *uploadTable) expire(now time.Time) {
	for _, u := range t.files {
		if !u.expires.After(now) {
			t.drop(u)
		}
	}
}

func (t *uploadTable) reconcile(offers map[string]protocol.Offer) {
	for _, u := range t.files {
		o := offers[u.agent]
		if !o.Has("attachments", "chunks") || !o.Has("controls", "agent.route") || !o.Has("controls", uploadCommand(u.spec.Project)) {
			t.drop(u)
		}
	}
}

func (t *uploadTable) close() {
	for _, u := range t.files {
		t.drop(u)
	}
}

// Verify the stored bytes and identity independently of the wire hash.
// A MIME declaration or filename alone cannot attach a native Codex image.
func (u *incomingFile) verify() bool {
	before, ok := fileIdentity(u.cache.path)
	if !ok || before != u.sealed {
		return false
	}
	f, err := os.Open(u.cache.path)
	if err != nil {
		return false
	}
	defer f.Close()
	if id, ok := fsutil.IdentityFile(f); !ok || id != u.sealed {
		return false
	}
	digest := sha256.New()
	var header [512]byte
	n, err := io.ReadFull(f, header[:min(int64(len(header)), before.Size)])
	if err != nil {
		return false
	}
	digest.Write(header[:n])
	if _, err = io.Copy(digest, io.LimitReader(f, before.Size-int64(n))); err != nil || !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), u.spec.SHA256) {
		return false
	}
	u.image = imageFormat(f, header[:n], before.Size)
	after, ok := fileIdentity(u.cache.path)
	return ok && after == u.sealed
}

// Check the container without allocating a pixel buffer. Codex decodes the
// actual image. Everything else remains an ordinary user-supplied file.
func imageFormat(f io.ReaderAt, header []byte, size int64) string {
	src := io.NewSectionReader(f, 0, size)
	switch http.DetectContentType(header) {
	case "image/png":
		cfg, err := png.DecodeConfig(src)
		if err == nil && cfg.Width > 0 && cfg.Height > 0 {
			return "png"
		}
	case "image/jpeg":
		cfg, err := jpeg.DecodeConfig(src)
		if err == nil && cfg.Width > 0 && cfg.Height > 0 {
			return "jpg"
		}
	case "image/gif":
		cfg, err := gif.DecodeConfig(src)
		if err == nil && cfg.Width > 0 && cfg.Height > 0 {
			return "gif"
		}
	case "image/webp":
		// The RIFF length excludes its first eight bytes. The first chunk
		// contains the simple, lossless or extended WebP header.
		if len(header) < 26 || int64(binary.LittleEndian.Uint32(header[4:8]))+8 != size {
			return ""
		}
		n := int64(binary.LittleEndian.Uint32(header[16:20]))
		if n > size-20 {
			return ""
		}
		switch string(header[12:16]) {
		case "VP8 ":
			if n >= 10 && string(header[23:26]) == "\x9d\x01\x2a" {
				return "webp"
			}
		case "VP8L":
			if n >= 5 && header[20] == 0x2f {
				return "webp"
			}
		case "VP8X":
			if n == 10 && size > 30 {
				return "webp"
			}
		}
	}
	return ""
}

type uploadBatch []*incomingFile

// Consume the entire batch once, before the host call. The resulting private
// files outlive the stream if the host accepts them or delivery is ambiguous.
func (t *uploadTable) take(ctx context.Context, agent, sid, project string, ids []string, text string) uploadBatch {
	if t == nil || len(ids) == 0 || !attachment.Valid(ids) {
		return nil
	}
	batch := make(uploadBatch, 0, len(ids))
	size := len(text) + len(attachmentHeading) + len(ids) - 1
	for _, key := range ids {
		u := t.files[key]
		if u == nil || u.agent != agent || u.spec.SessionID != sid || u.spec.Project != project || u.fd != nil {
			return nil
		}
		size += len(u.cache.path)
		batch = append(batch, u)
	}
	for _, u := range batch {
		delete(t.files, u.spec.AttachmentID)
	}
	for _, u := range batch {
		if size > 16384 || ctx.Err() != nil || !u.expires.After(time.Now()) || !u.verify() {
			batch.discard()
			return nil
		}
	}
	return batch
}

func (b uploadBatch) prompt(agent, text string) (string, []string) {
	paths := make([]string, 0, len(b))
	var images []string
	for _, u := range b {
		paths = append(paths, u.cache.path)
		if agent == "codex" && (u.image == "png" || u.image == "jpg" || u.image == "webp") {
			images = append(images, u.cache.path)
		}
	}
	return text + attachmentHeading + strings.Join(paths, "\n"), images
}

func (b uploadBatch) discard() {
	for _, u := range b {
		u.cache.remove()
	}
}
