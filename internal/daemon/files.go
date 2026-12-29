package daemon

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	"tapit/internal/agents"
	"tapit/internal/display"
	"tapit/internal/platform/fsutil"
	"tapit/protocol"
	"tapit/protocol/session"
)

// The enclosing control stream owns this bounded table. Nothing is published
// before authenticated history is returned; a phone can only echo handles.
type fileTable struct {
	byID       map[string]*fileReference
	order      []string
	images     map[imageKey]string
	deliveries map[deliveryKey]string
	imageBytes int
	imageIndex int
}
type fileReference struct {
	agent, session, path string
	version              string
	identity             fsutil.FileIdentity
	next                 int64
	image                *historyImage
	delivery             *deliveryKey
}

type deliveryKey struct {
	session, path string
	step          int
}

// A successful SendUserFile is distinct from a Markdown link. Bind the
// original regular file and expose only its basename. Both read paths still
// ask the live host for permission. Refreshes reuse a download in progress.
func (t *fileTable) registerDeliveries(sid string, e *session.Entry, extra *int) {
	for _, name := range e.DeliveredFiles {
		if *extra < 64 || len(e.Files) >= 128 {
			break
		}
		path := localPath((&url.URL{Scheme: "file", Path: name}).String())
		if path == "" || path != name || strings.ContainsAny(filepath.Base(path), "\\:") {
			continue
		}
		key := deliveryKey{sid, path, e.Step}
		ref := session.Reference{ID: t.deliveries[key], URI: "tapit-output:///" + url.PathEscape(filepath.Base(path))}
		if ref.ID == "" {
			ref.ID = uuid.NewString()
		}
		raw, err := json.Marshal(ref)
		if err != nil || !ref.Valid() || len(raw)+1 > *extra {
			continue
		}
		if t.deliveries[key] == "" {
			id, ok := fileIdentity(path)
			if !ok {
				continue
			}
			if t.deliveries == nil {
				t.deliveries = make(map[deliveryKey]string)
			}
			t.store(ref.ID, &fileReference{agent: "cc", session: sid, path: path, identity: id, delivery: &key})
			t.deliveries[key] = ref.ID
		} else {
			t.order = slices.DeleteFunc(t.order, func(id string) bool { return id == ref.ID })
			t.order = append(t.order, ref.ID)
		}
		*extra -= len(raw) + 1
		e.Files = append(e.Files, ref)
	}
}

var fileMarkdown = goldmark.New(goldmark.WithExtensions(extension.Table))
var visualLink = regexp.MustCompile("(?m)^[ ]{0,3}\\x{e200}visualize\\x{e202}(\\{[^\\r\\n]+\\})\\x{e201}[ \\t]*$")
var inlineVisual = regexp.MustCompile(`(?m)^ {0,3}::codex-(?:inline|live)-vis\{(?:file|path)="([^"\r\n]+)"[^\r\n]*\}[ \t]*$`)

func localPath(raw string) string {
	p := replyPath(raw, runtime.GOOS == "windows")
	if p == "" {
		return ""
	}
	native := filepath.FromSlash(p)
	if !filepath.IsAbs(native) || filepath.Clean(native) != native {
		return ""
	}
	return native
}

// Parse both host formats independent of the OS running the tests. Keep the
// spelling of actual file names, but check Windows components case-insensitively.
func replyPath(raw string, windows bool) string {
	if len(raw) > 4096 || strings.ContainsAny(raw, "\x00\r\n") {
		return ""
	}
	path, _, _ := strings.Cut(raw, "#")
	isURL := len(path) >= 8 && strings.EqualFold(path[:8], "file:///")
	if isURL {
		u, err := url.Parse(path)
		if err != nil || u.Host != "" || u.RawQuery != "" || u.ForceQuery || u.User != nil {
			return ""
		}
		path = u.Path
	} else {
		if strings.Contains(path, "?") {
			return ""
		}
		decoded, err := url.PathUnescape(path)
		if err != nil {
			return ""
		}
		path = decoded
	}
	if strings.ContainsAny(path, "\x00\r\n") {
		return ""
	}
	if windows {
		path = strings.ReplaceAll(path, "\\", "/")
		if isURL {
			path = strings.TrimPrefix(path, "/")
		}
		if len(path) < 4 || path[1:3] != ":/" || !(path[0] >= 'a' && path[0] <= 'z' || path[0] >= 'A' && path[0] <= 'Z') || strings.ContainsAny(path[2:], ":?*<>\"|") {
			return ""
		}
		path = strings.ToUpper(path[:1]) + path[1:]
		for part := range strings.SplitSeq(path[3:], "/") {
			if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return ""
			}
		}
	} else if !strings.HasPrefix(path, "/") || path == "/" {
		return ""
	}
	if pathpkg.Clean(path) != path {
		return ""
	}
	check := path
	if windows {
		check = strings.ToLower(check)
	}
	if display.PrivateFile(check) {
		return ""
	}
	for _, rule := range []struct{ dir, allowed string }{
		{"/.codex/", "visualizations/"}, {"/.gemini/", "antigravity/brain/"},
	} {
		rest := check
		for {
			_, tail, found := strings.Cut(rest, rule.dir)
			if !found {
				break
			}
			if !strings.HasPrefix(tail, rule.allowed) {
				return ""
			}
			rest = tail
		}
	}
	return path
}

func (t *fileTable) register(agent string, p *session.Page) {
	if t != nil && t.byID == nil {
		t.byID = make(map[string]*fileReference)
	}
	// Leave room for framing, the reply ID, and per-entry array keys. A
	// page already near the wire limit must not be lost to new handles.
	extra := 48000
	if t != nil {
		if raw, err := json.Marshal(p); err == nil {
			extra = min(extra, protocol.MaxBytes-len(raw)-3072)
		}
	}
	left, pixels := maxPageImages, 48_000_000
	for i := len(p.Entries) - 1; i >= 0; i-- {
		e := &p.Entries[i]
		e.Files = nil
		if e.Process != nil && e.Process.Kind == "view" {
			// Never accept handles from an adapter, or interpret a view as
			// a file delivery. Scope previews and originals to this stream.
			view := *e.Process
			view.Previews = nil
			e.Process = &view
			if t != nil {
				t.registerViews(agent, p.SessionID, e, &extra, &left, &pixels)
			}
			e.Outputs, e.DeliveredFiles = nil, nil
			continue
		}
		if e.Role == "user" {
			if t != nil && extra > 0 {
				t.registerImages(agent, p.SessionID, e, &extra, &left)
			}
			if e.Text == "" && len(e.Files) == 0 {
				e.Text = "[Image]"
			}
		}
		e.InputImages = nil
		if e.Role == "assistant" && len(e.Outputs) > 0 {
			if t != nil {
				t.registerOutputs(agent, p.SessionID, e, &extra, &left)
			}
			e.Outputs = nil
			if e.Text == "" && len(e.Files) == 0 {
				e.Text = "[Visualization]"
			}
		}
		if t != nil && agent == "cc" && e.Role == "assistant" && len(e.DeliveredFiles) != 0 {
			t.registerDeliveries(p.SessionID, e, &extra)
		}
		e.DeliveredFiles = nil
		if t == nil || e.Role != "assistant" || extra <= 0 || !strings.ContainsAny(e.Text, "[\ue200:") {
			continue
		}
		seen := map[string]bool{}
		add := func(raw string) {
			if seen[raw] || len(e.Files) >= 128 {
				return
			}
			path := localPath(raw)
			if path == "" {
				return
			}
			ref := session.Reference{ID: uuid.NewString(), URI: raw}
			if !ref.Valid() {
				return
			}
			buf, _ := json.Marshal(ref)
			if len(buf)+1 > extra {
				return
			}
			extra -= len(buf) + 1
			seen[raw] = true
			e.Files = append(e.Files, ref)
			t.store(ref.ID, &fileReference{agent: agent, session: p.SessionID, path: path})
		}
		raw := []byte(e.Text)
		document := fileMarkdown.Parser().Parse(text.NewReader(raw))
		_ = ast.Walk(document, func(node ast.Node, enter bool) (ast.WalkStatus, error) {
			if !enter {
				return ast.WalkContinue, nil
			}
			switch n := node.(type) {
			case *ast.Link:
				add(string(n.Destination))
			case *ast.Image:
				add(string(n.Destination))
			case *ast.Paragraph:
				if agent != "codex" || n.Parent() != document || n.Lines().Len() != 1 {
					break
				}
				line := strings.TrimSpace(string(n.Lines().Value(raw)))
				if m := visualLink.FindStringSubmatch(line); m != nil {
					var v struct{ Path string }
					if json.Unmarshal([]byte(m[1]), &v) == nil && strings.HasSuffix(v.Path, ".html") {
						add(v.Path)
					}
				} else if m := inlineVisual.FindStringSubmatch(line); m != nil && strings.HasSuffix(m[1], ".html") {
					add(m[1])
				}
			}
			return ast.WalkContinue, nil
		})
	}
}

// Retire handles when an agent leaves the negotiated catalog or a
// conversation is explicitly removed. Other rooms on the stream stay live.
func (t *fileTable) forget(agent, sid string) {
	if t == nil {
		return
	}
	t.order = slices.DeleteFunc(t.order, func(id string) bool {
		ref := t.byID[id]
		if ref.agent != agent || sid != "" && ref.session != sid {
			return false
		}
		t.drop(id)
		return true
	})
}

func (t *fileTable) drop(id string) {
	if key := t.byID[id].delivery; key != nil {
		delete(t.deliveries, *key)
	}
	if img := t.byID[id].image; img != nil {
		t.imageBytes -= len(img.data)
		delete(t.images, img.key)
	}
	delete(t.byID, id)
}

func fileIdentity(path string) (fsutil.FileIdentity, bool) {
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		return fsutil.FileIdentity{}, false
	}
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return fsutil.FileIdentity{}, false
	}
	id, ok := fsutil.IdentityAt(path, st)
	return id, ok && id.SingleLink() && id.Size >= 0 && id.Size < 1<<53
}

func (t *fileTable) read(ctx context.Context, agent string, owner agents.FileAuthority, q session.FileRead) (session.FileBlock, bool) {
	var empty session.FileBlock
	if t == nil || ctx.Err() != nil || !q.Valid() {
		return empty, false
	}
	ref := t.byID[q.Ref]
	if ref == nil || ref.agent != agent || ref.session != q.SessionID ||
		q.Offset > 0 && (q.Version != ref.version || q.Offset != ref.next) {
		return empty, false
	}
	if ref.image != nil && ref.path == "" {
		return ref.readInline(q)
	}
	id, ok := fileIdentity(ref.path)
	if !ok || q.Offset > id.Size || (q.Offset > 0 || ref.delivery != nil) && ref.identity != id || ctx.Err() != nil {
		return empty, false
	}
	if ref.image != nil {
		if ref.identity != id || time.Now().After(ref.image.expires) {
			return empty, false
		}
	} else if owner == nil || !owner.MayReadFile(ctx, q.SessionID, ref.path) || ctx.Err() != nil {
		return empty, false
	}
	f, err := os.Open(ref.path)
	if err != nil {
		return empty, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return empty, false
	}
	actual, ok := fsutil.IdentityFile(f)
	if !ok || actual != id {
		return empty, false
	}
	buf := make([]byte, min(int64(session.BlockSize), id.Size-q.Offset))
	if n, err := f.ReadAt(buf, q.Offset); err != nil || n != len(buf) {
		return empty, false
	}
	final, ok := fileIdentity(ref.path)
	if !ok || final != id || ctx.Err() != nil {
		return empty, false
	}
	if q.Offset == 0 {
		ref.version = uuid.NewString()
		ref.identity = id
	}
	ref.next = q.Offset + int64(len(buf))
	name := filepath.Base(ref.path)
	if ref.image != nil {
		name = ref.image.name
	}
	block := session.FileBlock{SessionID: q.SessionID, Ref: q.Ref, Offset: q.Offset, Version: ref.version, Name: name, Size: id.Size, Data: buf}
	return block, block.Valid()
}

type fileStream struct {
	ref    *fileReference
	file   *os.File
	id     fsutil.FileIdentity
	inline []byte
	head   session.FileStreamHead
}

func (s *fileStream) close() {
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
}

func (s *fileStream) readChunk(buf []byte, off int64, n int) ([]byte, bool) {
	if s.inline != nil {
		start := int(off - s.head.Offset)
		if start < 0 || start+n > len(s.inline) {
			return nil, false
		}
		return s.inline[start : start+n], true
	}
	if s.file == nil {
		return nil, false
	}
	read, err := s.file.ReadAt(buf[:n], off)
	if err != nil || read != n {
		return nil, false
	}
	return buf[:n], true
}

func (s *fileStream) verifyFinal() bool {
	if s.inline != nil {
		return true
	}
	final, ok := fileIdentity(s.ref.path)
	return ok && final == s.id
}

func (s *fileStream) commit() {
	s.ref.next = s.head.Offset + s.head.Length
}

func (s *fileStream) abort() {
	s.ref.next = -1
}

func (t *fileTable) openStream(ctx context.Context, agent string, owner agents.FileAuthority, q session.FileStream) (*fileStream, bool) {
	if t == nil || ctx.Err() != nil || !q.Valid() {
		return nil, false
	}
	ref := t.byID[q.Ref]
	if ref == nil || ref.agent != agent || ref.session != q.SessionID ||
		q.Offset > 0 && (q.Version != ref.version || q.Offset != ref.next) {
		return nil, false
	}
	limit := q.Limit
	if limit == 0 {
		limit = session.StreamBatchSize
	}
	if ref.image != nil && ref.path == "" {
		data := ref.image.data
		size := int64(len(data))
		if q.Offset > size || (size > 0 && q.Offset == size) {
			return nil, false
		}
		if q.Offset == 0 {
			ref.version = uuid.NewString()
		}
		length := min(limit, size-q.Offset)
		head := session.FileStreamHead{
			SessionID: q.SessionID, Ref: q.Ref, Offset: q.Offset, Version: ref.version,
			Name: ref.image.name, Size: size, Length: length,
		}
		if !q.Matches(head) {
			return nil, false
		}
		return &fileStream{ref: ref, inline: data[q.Offset : q.Offset+length], head: head}, true
	}
	id, ok := fileIdentity(ref.path)
	if !ok || q.Offset > id.Size || (id.Size > 0 && q.Offset == id.Size) ||
		(q.Offset > 0 || ref.delivery != nil) && ref.identity != id || ctx.Err() != nil {
		return nil, false
	}
	if ref.image != nil {
		if ref.identity != id || time.Now().After(ref.image.expires) {
			return nil, false
		}
	} else if owner == nil || !owner.MayReadFile(ctx, q.SessionID, ref.path) || ctx.Err() != nil {
		return nil, false
	}
	f, err := os.Open(ref.path)
	if err != nil {
		return nil, false
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, false
	}
	actual, ok := fsutil.IdentityFile(f)
	if !ok || actual != id {
		_ = f.Close()
		return nil, false
	}
	if q.Offset == 0 {
		ref.version = uuid.NewString()
		ref.identity = id
	}
	name := filepath.Base(ref.path)
	if ref.image != nil {
		name = ref.image.name
	}
	length := min(limit, id.Size-q.Offset)
	head := session.FileStreamHead{
		SessionID: q.SessionID, Ref: q.Ref, Offset: q.Offset, Version: ref.version,
		Name: name, Size: id.Size, Length: length,
	}
	if !q.Matches(head) {
		_ = f.Close()
		return nil, false
	}
	return &fileStream{ref: ref, file: f, id: id, head: head}, true
}
