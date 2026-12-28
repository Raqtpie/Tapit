package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"tapit/internal/platform/fsutil"
	"tapit/protocol/attachment"
	"tapit/protocol/session"
	"tapit/protocol/textsafe"
)

const maxInputImage = 16 << 20
const maxHistoryImages = 32 << 20

type threadImageRef struct {
	TurnID, ItemID, SourceKey string
	Index                     *int
}
type imageSource struct {
	index     int
	path, url string
	ref       *threadImageRef
}

// Native user inputs are a tagged union. Keep image sources private and
// separate from Content, which is also used to interpret question answers.
func (i *item) decodeUserContent(data json.RawMessage) error {
	var parts []struct {
		Type, Text, Path, URL, FileID string
		ImageRef                      *threadImageRef
	}
	if err := json.Unmarshal(data, &parts); err != nil {
		return err
	}
	for n, v := range parts {
		i.Content = append(i.Content, struct{ Type, Text string }{v.Type, v.Text})
		if len(i.sources) >= 128 {
			continue
		}
		switch v.Type {
		case "localImage":
			if filepath.IsAbs(v.Path) {
				i.sources = append(i.sources, imageSource{index: n, path: v.Path})
			}
		case "image":
			if v.ImageRef != nil || strings.HasPrefix(v.URL, "data:image/") || v.FileID != "" || strings.HasPrefix(v.URL, "https://") || strings.HasPrefix(v.URL, "http://") {
				i.sources = append(i.sources, imageSource{index: n, url: v.URL, ref: v.ImageRef})
			}
		}
	}
	return nil
}

func imageSuffix(mime string) string {
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	}
	return ""
}

func inlineImage(url string, limit int) []byte {
	meta, raw, ok := strings.Cut(url, ";base64,")
	if !ok || !strings.HasPrefix(meta, "data:image/") || len(raw) == 0 || len(raw) > base64.StdEncoding.EncodedLen(limit) {
		return nil
	}
	mime := strings.TrimPrefix(meta, "data:")
	if imageSuffix(mime) == "" {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(data) > limit || http.DetectContentType(data) != mime {
		return nil
	}
	return data
}

var clipboardName = regexp.MustCompile(`(?i)^codex-clipboard-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\.(jpeg|jpg|png|webp|gif)$`)

// The permission to read a structured image is narrower than permission
// to read arbitrary files. Only an explicitly bound project or Desktop's
// clipboard slot directly inside this user's temp directory qualifies.
// The daemon independently owns and authorizes its private upload cache.
func imageRoot(p project, path string) (string, string) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsFunc(path, textsafe.Unsafe) || strings.ContainsAny(path, "\\:") {
		return "", ""
	}
	path = fsutil.RegistrationPath(path)
	parent, name := filepath.Dir(path), filepath.Base(path)
	if !attachment.InputName(name) {
		return "", ""
	}
	if parent == fsutil.RegistrationPath(filepath.Clean(os.TempDir())) && clipboardName.MatchString(name) {
		return parent, name
	}
	if p.detached || !p.valid() {
		return "", ""
	}
	rel, err := filepath.Rel(p.Dir, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", ""
	}
	clean := strings.ToLower(filepath.ToSlash(path))
	if strings.Contains(clean, "/tapit/uploads/") {
		return "", ""
	}
	for _, part := range strings.Split(clean, "/") {
		if strings.HasPrefix(part, ".") || part == "keychains" || part == "credentials" || part == "cookies" || part == "login data" {
			return "", ""
		}
	}
	return p.Dir, rel
}

func (h *historyImages) localInputImage(ctx context.Context, path string, limit int) []byte {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".jpeg" {
		ext = ".jpg"
	}
	switch ext {
	case ".jpg", ".png", ".gif", ".webp":
	default:
		return nil
	}
	dir, rel := imageRoot(h.project, path)
	if dir == "" || dir == h.project.Dir && !h.client.mayReadBoundFile(ctx, h.threadID, path) {
		return nil
	}
	return localImageBytes(dir, rel, ext, limit)
}

func localImageBytes(dir, rel, ext string, limit int) []byte {
	actual, err := filepath.EvalSymlinks(filepath.Join(dir, rel))
	if err != nil || actual != filepath.Join(dir, rel) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	st, err := root.Lstat(rel)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > int64(limit) {
		return nil
	}
	id, ok := fsutil.IdentityAt(actual, st)
	if !ok || !id.SingleLink() {
		return nil
	}
	file, err := root.Open(rel)
	if err != nil {
		return nil
	}
	defer file.Close()
	if current, ok := fsutil.IdentityFile(file); !ok || current != id {
		return nil
	}
	var header [512]byte
	n, err := io.ReadFull(file, header[:min(int64(len(header)), st.Size())])
	if err != nil || imageSuffix(http.DetectContentType(header[:n])) != ext {
		return nil
	}
	data := make([]byte, int(st.Size()))
	copy(data, header[:n])
	if _, err = io.ReadFull(file, data[n:]); err != nil {
		return nil
	}
	if current, ok := fsutil.IdentityFile(file); !ok || current != id {
		return nil
	}
	return data
}

type historyImages struct {
	client   *client
	threadID string
	project  project
	left     int
}

// Paths mentioned in a Tapit upload are resolved by the daemon, which
// can check the original upload/session binding. Do not attach them twice.
func (i item) tapitImage(path string) bool {
	for _, v := range i.Content {
		if v.Type != "text" {
			continue
		}
		_, paths := attachment.ParsePaths(v.Text)
		if slices.Contains(paths, path) {
			return true
		}
	}
	return false
}

// A deferred reference is scoped to one saved item and the index in the
// full content array. Never follow a reference into another turn or item.
func (h *historyImages) imageURL(ctx context.Context, turnID, itemID string, src imageSource) string {
	ref := src.ref
	if ref == nil {
		return src.url
	}
	if turnID == "" || itemID == "" || ref.TurnID != turnID || ref.ItemID != itemID || ref.Index == nil || *ref.Index != src.index {
		return ""
	}
	params := object{"threadId": h.threadID, "turnId": turnID, "itemId": itemID, "index": src.index}
	if ref.SourceKey != "" {
		params["sourceKey"] = ref.SourceKey
	}
	var result struct{ URL string }
	if err := h.client.call(ctx, "thread/images/read", params, &result); err != nil {
		return ""
	}
	return result.URL
}

// History walks backwards. Prefer recent turns and retain image order within each user message.
func (h *historyImages) load(ctx context.Context, t turn) {
	for n := len(t.Items) - 1; n >= 0; n-- {
		it := &t.Items[n]
		if it.generated != nil && h.left > 0 && ctx.Err() == nil {
			it.output = h.generatedBytes(it.ID, *it.generated, min(h.left, maxInputImage))
			it.generated = nil
			h.left -= len(it.output)
		}
		for _, src := range it.sources {
			if ctx.Err() != nil {
				return
			}
			var img session.InputImage
			limit := min(h.left, maxInputImage)
			if src.path != "" {
				if it.tapitImage(src.path) {
					continue
				}
				if name := filepath.Base(src.path); attachment.InputName(name) {
					img.Name = name
				}
				if limit > 0 {
					img.Data = h.localInputImage(ctx, src.path, limit)
				}
			} else if limit > 0 {
				url := h.imageURL(ctx, t.ID, it.ID, src)
				img.Data = inlineImage(url, limit)
				if len(img.Data) > 0 {
					img.Name = "image-" + strconv.Itoa(len(it.inputImages)+1) + imageSuffix(http.DetectContentType(img.Data))
				}
			}
			h.left -= len(img.Data)
			it.inputImages = append(it.inputImages, img)
		}
	}
}
