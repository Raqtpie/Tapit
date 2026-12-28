package codex

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/protocol/session"
)

// Only the model is simulated. The independent native client submits the
// Desktop-shaped inputs and the adapter rebuilds them from persisted turns.
func TestIsolatedCodexInputHistory(t *testing.T) {
	ctx, c, desktop, _ := isolatedCatalogServer(t, "TAPIT_CODEX_IMAGE_CLI", nil)
	paths := syntheticLocalImages(t, c.serverHome)
	tmp := filepath.Dir(paths[0])
	t.Setenv("TMPDIR", tmp)
	p := c.cfg.Projects[0]
	bytesAt := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	clipboard := filepath.Join(tmp, "codex-clipboard-b42d56de-a000-404f-b002-111111111111.jpg")
	jpeg, png, webp := bytesAt(paths[1]), bytesAt(paths[0]), bytesAt(paths[2])
	inside := filepath.Join(p.Dir, "project image.webp")
	if err := os.WriteFile(clipboard, jpeg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inside, webp, 0600); err != nil {
		t.Fatal(err)
	}
	url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	makeThread := func() string {
		t.Helper()
		var opened threadResult
		if e := desktop.call(ctx, "thread/start", object{"cwd": p.Dir, "projectId": p.Native, "ephemeral": false, "historyMode": "paginated"}, &opened); e != nil {
			t.Fatal(e)
		}
		return opened.Thread.ID
	}
	submit := func(id string, input ...object) turn {
		t.Helper()
		var started struct{ Turn turn }
		if e := desktop.call(ctx, "turn/start", object{"threadId": id, "input": input}, &started); e != nil {
			t.Fatal(e)
		}
		for until := time.Now().Add(5 * time.Second); ; time.Sleep(12 * time.Millisecond) {
			r, e := desktop.turns(ctx, id, 1, "")
			if e == nil && len(r.Data) == 1 && r.Data[0].ID == started.Turn.ID && r.Data[0].Status == "completed" {
				return r.Data[0]
			}
			if time.Now().After(until) {
				t.Fatal("missing completed host turn", e)
			}
		}
	}
	text := func(s string) object { return object{"type": "text", "text": s, "text_elements": []any{}} }
	const body = "这个复制选区也有点问题 另外是\n\nmarkdown的&#x20;\n```\nxxx\n```\n\n应该要支持复制"
	wrapped := wrappedRequest(body, clipboard, paths[0], inside)
	a, b := makeThread(), makeThread()
	host := submit(a, text(wrapped), object{"type": "localImage", "path": clipboard}, object{"type": "image", "url": url}, object{"type": "localImage", "path": inside})
	// Full history returns localImage as a path and inline images as data
	// URLs on this build. thread/images/read retrieves the latter only.
	var user item
	for _, it := range host.Items {
		if it.Type == "userMessage" {
			user = it
			break
		}
	}
	if len(user.sources) != 3 || user.sources[0].path != clipboard || user.sources[1].url != url || user.sources[2].path != inside {
		t.Fatal("unexpected native image structure")
	}
	var image struct{ URL string }
	params := object{"threadId": a, "turnId": host.ID, "itemId": user.ID, "index": 2}
	if e := desktop.call(ctx, "thread/images/read", params, &image); e != nil || image.URL != url {
		t.Fatal("inline image read", e)
	}
	params["index"] = 1
	if e := desktop.call(ctx, "thread/images/read", params, nil); e == nil {
		t.Fatal("unexpected local image byte lookup")
	}
	submit(a, object{"type": "image", "url": url})
	submit(b, text(wrappedRequest("second session", clipboard)))
	read := func(client *client, id string) []session.Entry {
		t.Helper()
		page, e := client.History(ctx, session.History{SessionID: prefix + id})
		if e != nil || !page.Valid() {
			t.Fatal("invalid history", e)
		}
		raw, err := json.Marshal(page)
		if err != nil || bytes.Contains(raw, []byte("data:image/")) || bytes.Contains(raw, []byte(tmp)) || bytes.Contains(raw, []byte("Files mentioned")) {
			t.Fatal("leaked native metadata")
		}
		return page.Entries
	}
	check := func(client *client) {
		t.Helper()
		rows := read(client, a)
		if len(rows) != 4 || rows[0].Text != body || len(rows[0].InputImages) != 3 || rows[1].Text != "done" || rows[2].Text != "" || len(rows[2].InputImages) != 1 || !bytes.Equal(rows[2].InputImages[0].Data, png) || rows[3].Text != "done" {
			t.Fatal("wrong visible entries", len(rows))
		}
		for i, want := range [][]byte{jpeg, png, webp} {
			if !bytes.Equal(rows[0].InputImages[i].Data, want) {
				t.Fatal("image mismatch", i)
			}
		}
		rows = read(client, b)
		if len(rows) != 2 || len(rows[0].InputImages) != 0 || !strings.Contains(rows[0].Text, filepath.Base(clipboard)) || !strings.Contains(rows[0].Text, "second session") {
			t.Fatal("plain text caused cross-session image read")
		}
	}
	check(c)
	fresh, e := dial(ctx, c.cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.shutdown()
	check(fresh)
	before := 0
	for i, count := range []int{0, 1, 0, 3} {
		page, e := fresh.History(ctx, session.History{SessionID: prefix + a, Reader: "separate", Limit: 1, Before: before})
		if e != nil || !page.Valid() || len(page.Entries) != 1 || len(page.Entries[0].InputImages) != count || page.More != (i < 3) {
			t.Fatal("paging lost or duplicated a message", i, e)
		}
		before = page.Entries[0].Step
	}
	if err := os.Remove(clipboard); err != nil {
		t.Fatal(err)
	}
	rows := read(c, a)
	if len(rows[0].InputImages) != 2 || !strings.Contains(rows[0].Text, filepath.Base(clipboard)) {
		t.Fatal("missing filename fallback")
	}
	t.Log("verified clipboard, inline and project images, image-only turn, exact Markdown, filename fallback, isolation, reconnect and 4 one-row pages")
}
