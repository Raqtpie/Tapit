package daemon

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"tapit/internal/platform/fsutil"
	"tapit/protocol/attachment"
	"tapit/protocol/session"
)

const (
	maxInputImage   = 16 << 20
	maxPageImages   = 32 << 20
	maxImageCache   = 64 << 20
	imageMarkerSize = 2 * sha256.Size
)

type imageKey struct {
	agent, session string
	digest         [sha256.Size]byte
}

type historyImage struct {
	key     imageKey
	name    string
	data    []byte
	expires time.Time
}

// A refresh must not replace an in-flight version or store duplicate bytes.
// Keep the current page at the hot end of the stream-local reference table.
func (t *fileTable) store(id string, ref *fileReference) {
	added := 0
	if ref.image != nil {
		added = len(ref.image.data)
	}
	for len(t.order) >= 2048 || t.imageBytes+added > maxImageCache {
		i := 0
		if t.imageBytes+added > maxImageCache {
			i = slices.IndexFunc(t.order, func(key string) bool { img := t.byID[key].image; return img != nil && len(img.data) > 0 })
		}
		t.drop(t.order[i])
		t.order = slices.Delete(t.order, i, i+1)
	}
	t.byID[id] = ref
	t.order = append(t.order, id)
	if ref.image != nil {
		if t.images == nil {
			t.images = make(map[imageKey]string)
		}
		t.images[ref.image.key] = id
		t.imageBytes += added
	}
}

func (t *fileTable) registerImages(agent, sid string, e *session.Entry, extra, left *int) {
	seen := make(map[imageKey]bool)
	add := func(ref *fileReference, ext string, size int) {
		if ext == "" || size > *left || *extra < 128 || len(e.Files) >= 128 {
			return
		}
		key := ref.image.key
		if seen[key] {
			return
		}
		seen[key] = true
		id := t.images[key]
		if prior := t.byID[id]; prior != nil {
			// If the same image was originally supplied as a cache file,
			// refresh its verified source when a newer copy supersedes it.
			if prior.path != "" && (len(ref.image.data) > 0 || prior.identity != ref.identity) {
				ref.image.name = prior.image.name
				ref.version, ref.next = prior.version, prior.next
				t.order = slices.DeleteFunc(t.order, func(key string) bool { return key == id })
				delete(t.byID, id)
				ref.image.data = bytes.Clone(ref.image.data)
				t.store(id, ref)
			} else {
				ref = prior
				t.order = slices.DeleteFunc(t.order, func(key string) bool { return key == id })
				t.order = append(t.order, id)
			}
		} else {
			id = uuid.NewString()
			t.imageIndex++
			ref.image.name = fmt.Sprintf("image-%d.%s", t.imageIndex, ext)
			ref.image.data = bytes.Clone(ref.image.data)
			t.store(id, ref)
		}
		*left -= size
		*extra -= 128
		e.Files = append(e.Files, session.Reference{ID: id, URI: "tapit-image:///" + ref.image.name})
	}
	for _, image := range e.InputImages {
		b := image.Data
		if len(b) == 0 || len(b) > maxInputImage || len(b) > *left {
			continue
		}
		ext := imageFormat(bytes.NewReader(b), b[:min(len(b), 512)], int64(len(b)))
		if ext == "" {
			continue
		}
		img := &historyImage{key: imageKey{agent, sid, sha256.Sum256(b)}, data: b}
		add(&fileReference{agent: agent, session: sid, image: img}, ext, len(b))
	}
	_, paths := attachment.ParsePaths(e.Text)
	for _, path := range paths {
		if *left <= 0 || *extra < 128 || len(e.Files) >= 128 {
			break
		}
		if ref, ext := uploadedImage(agent, sid, path); ref != nil {
			add(ref, ext, int(ref.identity.Size))
		}
	}
}

// Keep native output bytes on this connection, out of the JSON history
// frame. Domain-separate identical input and output bytes so an upload
// handle can never acquire the meaning of a generated document.
func (t *fileTable) registerOutputs(agent, sid string, e *session.Entry, extra, left *int) {
	for _, output := range e.Outputs {
		b := output.Data
		if len(b) == 0 || len(b) > min(*left, maxInputImage) || *extra < 128 || len(e.Files) >= 128 {
			continue
		}
		scheme, prefix, ext := "tapit-output:///", "generated", ""
		switch {
		case agent == "cc" && output.Widget:
			if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
				continue
			}
			scheme, prefix, ext = "tapit-visual:///", "visual", "html"
		case agent == "codex" && !output.Widget:
			ext = imageFormat(bytes.NewReader(b), b[:min(len(b), 512)], int64(len(b)))
			if ext == "" {
				continue
			}
		default:
			continue
		}
		ref := t.inlineOutput(agent, sid, scheme, prefix, ext, b, b)
		*extra -= 128
		*left -= len(b)
		e.Files = append(e.Files, ref)
	}
}

// For thumbnails the key includes the source bytes so repeated history
// reads reuse the reduced image without another decode.
func (t *fileTable) inlineOutput(agent, sid, scheme, prefix, ext string, source, b []byte) session.Reference {
	hash := sha256.New()
	hash.Write([]byte(scheme))
	hash.Write(source)
	key := imageKey{agent, sid, [sha256.Size]byte(hash.Sum(nil))}
	id := t.images[key]
	if prior := t.byID[id]; prior != nil {
		t.order = slices.DeleteFunc(t.order, func(k string) bool { return k == id })
		t.order = append(t.order, id)
	} else {
		if len(b) == 0 {
			return session.Reference{}
		}
		t.imageIndex++
		id = uuid.NewString()
		name := fmt.Sprintf("%s-%d.%s", prefix, t.imageIndex, ext)
		img := &historyImage{key: key, name: name, data: bytes.Clone(b)}
		t.store(id, &fileReference{agent: agent, session: sid, image: img})
	}
	return session.Reference{ID: id, URI: scheme + t.byID[id].image.name}
}

func (ref *fileReference) readInline(q session.FileRead) (session.FileBlock, bool) {
	data := ref.image.data
	if q.Offset >= int64(len(data)) {
		return session.FileBlock{}, false
	}
	if q.Offset == 0 {
		ref.version = uuid.NewString()
	}
	ref.next = min(q.Offset+session.BlockSize, int64(len(data)))
	b := session.FileBlock{SessionID: q.SessionID, Ref: q.Ref, Offset: q.Offset, Version: ref.version, Name: ref.image.name, Size: int64(len(data)), Data: bytes.Clone(data[q.Offset:ref.next])}
	return b, b.Valid()
}

// Only an acknowledged user submission can bind a cached upload to a
// later authenticated history read. Keep no plaintext session IDs on disk.
func imageBinding(agent, sid, path string, id fsutil.FileIdentity, digest [sha256.Size]byte) [sha256.Size]byte {
	return sha256.Sum256([]byte(fmt.Sprintf("tapit-input %q %q %q %v %x", agent, sid, path, id, digest)))
}

func (b uploadBatch) retain(agent, sid string) {
	for _, u := range b {
		var payload []byte
		if sid != "" && u.image != "" && u.sealed.Size <= maxInputImage {
			digest := [sha256.Size]byte(u.digest.Sum(nil))
			binding := imageBinding(agent, sid, u.cache.path, u.sealed, digest)
			payload = append(digest[:], binding[:]...)
		}
		if newMarker(u.cache.marker(), payload) {
			_ = os.Remove(u.cache.marker() + ".pending")
		}
	}
}

// The text trailer is only a candidate. Check the exact private cache layout,
// marker, file identity and session binding before reading any payload bytes.
func uploadedImage(agent, sid, path string) (*fileReference, string) {
	base := uploadCache(false)
	dir := filepath.Dir(filepath.Dir(path))
	if base == "" || filepath.Dir(dir) != base || !attachment.ID(filepath.Base(dir)) || filepath.Join(dir, "data", filepath.Base(path)) != path {
		return nil, ""
	}
	id, ok := fileIdentity(path)
	if !ok || id.Size <= 0 || id.Size > maxInputImage {
		return nil, ""
	}
	c := cachedUpload{path: path, id: id.ID()}
	marker := c.marker()
	info, err := os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != imageMarkerSize || time.Since(info.ModTime()) >= uploadLifetime {
		return nil, ""
	}
	m, err := os.OpenInRoot(dir, filepath.Base(marker))
	if err != nil {
		return nil, ""
	}
	defer m.Close()
	var raw [imageMarkerSize]byte
	if _, err = io.ReadFull(m, raw[:]); err != nil {
		return nil, ""
	}
	digest := [sha256.Size]byte(raw[:sha256.Size])
	if imageBinding(agent, sid, path, id, digest) != [sha256.Size]byte(raw[sha256.Size:]) {
		return nil, ""
	}
	f, err := os.OpenInRoot(dir, filepath.Join("data", filepath.Base(path)))
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	actual, ok := fsutil.IdentityFile(f)
	if !ok || actual != id {
		return nil, ""
	}
	var header [512]byte
	n, err := io.ReadFull(f, header[:min(int64(len(header)), id.Size)])
	if err != nil {
		return nil, ""
	}
	ext := imageFormat(f, header[:n], id.Size)
	if ext == "" {
		return nil, ""
	}
	img := &historyImage{key: imageKey{agent, sid, digest}, expires: info.ModTime().Add(uploadLifetime)}
	return &fileReference{agent: agent, session: sid, path: path, identity: id, image: img}, ext
}
