package codex

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

func syntheticLocalImages(t *testing.T, home string) []string {
	t.Helper()
	cache := filepath.Join(filepath.Dir(home), "合成 缓存")
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	pattern := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := 0; i < 8; i++ {
		for j := 0; j < 8; j++ {
			pattern.SetRGBA(i, j, color.RGBA{R: byte(i * 31), G: byte(j * 16), B: 31, A: 255})
		}
	}
	var p, j bytes.Buffer
	if err := png.Encode(&p, pattern); err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(&j, pattern, nil); err != nil {
		t.Fatal(err)
	}
	// A lossless 3x3 greyscale WebP with pixel levels 48..56.
	w, err := base64.StdEncoding.DecodeString("UklGRjIAAABXRUJQVlA4TCYAAAAvAoAAAEcgkE12o/z9cliYhZn/7DAoaiSFDV6hPfGEJyL6H6vLHw==")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for i, data := range [][]byte{p.Bytes(), j.Bytes(), w} {
		name := filepath.Join(cache, []string{"one.png", "two.jpeg", "three.webp"}[i])
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, name)
	}
	return paths
}

// A real App Server resolves localImage into image data inside the selected
// user message. The loopback responder never reads the attachment files.
func TestIsolatedCodexLocalImages(t *testing.T) {
	release := make(chan struct{})
	ctx, c, peer, requests := isolatedCatalogServer(t, "TAPIT_CODEX_IMAGE_CLI", release)
	defer close(release)
	c.cfg.PermissionSwitch = true
	paths := syntheticLocalImages(t, c.serverHome)
	// Use the real layout for these synthetic cache entries. The Codex
	// adapter must leave cache reads and ownership checks to the daemon.
	for i, src := range paths {
		data := filepath.Join(filepath.Dir(src), "Tapit", "uploads", fmt.Sprintf("%032x", i+1), "data")
		if err := os.MkdirAll(data, 0700); err != nil {
			t.Fatal(err)
		}
		paths[i] = filepath.Join(data, filepath.Base(src))
		if err := os.Rename(src, paths[i]); err != nil {
			t.Fatal(err)
		}
	}
	const refs = "\n\n[Tapit attachments]\n"
	q := session.Start{Agent: "codex", Project: c.cfg.Projects[0].ID, Text: "isolated first image" + refs + paths[0], Permission: "approve-for-me", LocalImages: paths[:1]}
	a, e := c.Start(ctx, q)
	if e != nil {
		t.Fatal("start", e)
	}
	read := func(id, text string, images []string, entries int) {
		t.Helper()
		var req catalogRequest
		select {
		case req = <-requests:
		case <-ctx.Done():
			t.Fatal("missing model invocation")
		}
		var input []struct {
			Role    string
			Content json.RawMessage
		}
		if json.Unmarshal(req.Input, &input) != nil {
			t.Fatal("missing model input")
		}
		var parts []struct {
			Type, Text string
			URL        string `json:"image_url"`
		}
		for i := len(input) - 1; i >= 0; i-- {
			if input[i].Role == "user" {
				if json.Unmarshal(input[i].Content, &parts) != nil {
					t.Fatal("missing user message")
				}
				break
			}
		}
		n, m := 0, 0
		for _, v := range parts {
			switch v.Type {
			case "input_text":
				if v.Text == text {
					m++
				}
			case "input_image":
				n++
				mime, encoded, ok := strings.Cut(v.URL, ";base64,")
				if !ok || !strings.HasPrefix(mime, "data:image/") {
					t.Fatal("not an inline image")
				}
				b, e := base64.StdEncoding.DecodeString(encoded)
				if e != nil || n > len(images) {
					t.Fatal("unexpected model image")
				}
				expected, e := os.ReadFile(images[n-1])
				if e != nil || !bytes.Equal(b, expected) {
					t.Fatal("image order or contents changed", mime)
				}
				t.Logf("received %s (%d bytes), identical to source", mime, len(b))
			}
		}
		if n != len(images) || m != 1 || len(images) == 0 && (bytes.Contains(req.Input, []byte(filepath.Dir(paths[0]))) ||
			bytes.Contains(req.Input, []byte("data:image/")) || bytes.Contains(req.Input, []byte("isolated first image"))) {
			t.Fatalf("wrong input or leaked image path: images=%d text=%d", n, m)
		}
		if entries == 2 && len(images) > 0 {
			var live struct {
				Thread thread
				nativePermissions
			}
			if e := peer.call(ctx, "thread/resume", object{"threadId": nativeID(id), "excludeTurns": true}, &live); e != nil || live.key().mode != q.Permission || live.Thread.Status.Type != "active" {
				t.Fatal("first turn review setting", e)
			}
		}
		select {
		case release <- struct{}{}:
		case <-ctx.Done():
			t.Fatal("model invocation did not finish")
		}
		for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			h, e := c.History(ctx, session.History{SessionID: id})
			if e != nil {
				t.Fatal("history", e)
			}
			result, e := c.Read(ctx, session.Read{SessionID: id, Step: -1})
			delta, ok := result.(message.Delta)
			if e != nil || !ok {
				t.Fatal("read", e)
			}
			if delta.Final && delta.State == "completed" && len(h.Entries) == entries && h.Entries[entries-1].Text == "done" {
				if h.Entries[entries-2].Role != "user" || h.Entries[entries-2].Text != text {
					t.Fatal("wrong visible user item")
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("wrong number of history entries %d", len(h.Entries))
			}
		}
	}
	read(a.ID, q.Text, q.LocalImages, 2)
	next := message.Send{SessionID: a.ID, Text: "isolated follow-up" + refs + strings.Join(paths[1:], "\n"), LocalImages: paths[1:]}
	if e := c.Send(ctx, next); e != nil {
		t.Fatal("send", e)
	}
	read(a.ID, next.Text, next.LocalImages, 4)
	bText := "ordinary text about an example.png"
	b, e := c.Start(ctx, session.Start{Agent: "codex", Project: q.Project, Text: bText})
	if e != nil || a.ID == b.ID {
		t.Fatal("second session", e)
	}
	read(b.ID, bText, nil, 2)
	// Rebuild the adapter from native history. Image parts must not turn
	// into extra bubbles or expose the cache path as additional content.
	fresh, err := dial(ctx, c.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.shutdown()
	for id, want := range map[string][]string{a.ID: {q.Text, "done", next.Text, "done"}, b.ID: {bText, "done"}} {
		h, err := fresh.History(ctx, session.History{SessionID: id})
		if err != nil || len(h.Entries) != len(want) {
			t.Fatal("wrong reconstructed history", err)
		}
		for i, line := range h.Entries {
			if line.Text != want[i] || len(line.InputImages) != 0 {
				t.Fatal("unexpected text or image metadata")
			}
		}
	}
	t.Log("verified first permission, single prompt, follow-up with two images, independent text-only session and reconnect")
	if len(requests) != 0 {
		t.Fatal("unexpected model invocation")
	}
}
