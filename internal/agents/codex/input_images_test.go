package codex

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tapit/protocol/session"
)

func testInlinePNG(t *testing.T) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

func TestHistoryInputImageBoundaries(t *testing.T) {
	data, url := testInlinePNG(t)
	if !bytes.Equal(inlineImage(url, len(data)), data) || inlineImage(url, len(data)-1) != nil {
		t.Fatal("inline byte limits")
	}
	for _, bad := range []string{"file:///not-local.png", "https://invalid.invalid/image.png", "data:text/html;base64,AAAA", strings.Replace(url, "png", "jpeg", 1), "data:image/png;base64,SGVsbG8=", "data:image/png;base64,broken@"} {
		if inlineImage(bad, maxInputImage) != nil {
			t.Fatal("accepted invalid data")
		}
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", root)
	name := "codex-clipboard-00000000-a001-4001-8002-000000000001.png"
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	reader := historyImages{left: len(data)}
	if got := reader.localInputImage(t.Context(), path, len(data)); !bytes.Equal(got, data) {
		t.Fatal("structured clipboard image not read")
	}
	if reader.localInputImage(t.Context(), path, len(data)-1) != nil {
		t.Fatal("oversized image")
	}
	// No local file reads are authorized by a user-provided path, even if
	// it has a valid clipboard name and points at an existing image.
	text := wrappedRequest("look here", path)
	if got, images := userEntry(text, nil); len(images) != 0 || !strings.Contains(got, name) || strings.Contains(got, root) {
		t.Fatal("text granted access or leaked a path")
	}
	other := filepath.Join(root, "codex-clipboard-00000000-a001-4001-8002-000000000002.png")
	if os.Symlink(path, other) == nil && reader.localInputImage(t.Context(), other, len(data)) != nil {
		t.Fatal("read symlink")
	}
	if hard := filepath.Join(root, "another"); os.Link(path, hard) == nil && reader.localInputImage(t.Context(), path, len(data)) != nil {
		t.Fatal("read multiply linked image")
	}
	p := project{Dir: root, ID: "test"}
	for _, bad := range []string{root + "/.config/private.png", root + "/.ssh/sample.png", root + "/Credentials/key.png", root + "/Tapit/uploads/item/data/f.png", root + "/other/../a.png", root + "-other/" + name, "relative.png", "file://" + path} {
		if dir, _ := imageRoot(p, bad); dir != "" {
			t.Fatal("accepted disallowed directory")
		}
	}
	cases := []string{filepath.Join(root, "other.png"), filepath.Join(root, "codex-clipboard-no-id.png"), filepath.Join(root, "sub", name)}
	for _, bad := range cases {
		if dir, _ := imageRoot(project{}, bad); dir != "" {
			t.Fatal("unexpected clipboard authority")
		}
	}
}

func TestInlineImagePageBudgetPrefersNewest(t *testing.T) {
	data, url := testInlinePNG(t)
	row := func(id string) item { return item{ID: id, Type: "userMessage", sources: []imageSource{{url: url}}} }
	turn := turn{ID: "one", Items: []item{row("old"), row("new")}}
	images := historyImages{left: len(data)}
	images.load(t.Context(), turn)
	rows := turn.appendHistory(nil, selection{})
	if len(rows) != 2 || len(rows[0].InputImages) != 1 || !bytes.Equal(rows[0].InputImages[0].Data, data) || rows[0].Text != "" ||
		len(rows[1].InputImages) != 0 || rows[1].Text != "[Image]" || images.left != 0 {
		t.Fatal("budget did not retain newest image-only message")
	}
}

func TestDeferredInputImageBoundToNativeItem(t *testing.T) {
	f := newSessionFixture(t)
	f.client.bind(f.project, tid)
	bytesExpected, url := testInlinePNG(t)
	ctx := t.Context()
	done := make(chan session.Page, 1)
	go func() {
		page, e := f.client.History(ctx, session.History{SessionID: prefix + tid})
		if e != nil {
			t.Error(e)
		}
		done <- page
	}()
	part := func(turnID, itemID string, index int) object {
		return object{"type": "image", "imageRef": object{"turnId": turnID, "itemId": itemID, "index": index, "sourceKey": "source"}}
	}
	input := []object{part("another", "message", 0), part("turn", "other", 1), part("turn", "message", 1), part("turn", "message", 3)}
	f.next("thread/turns/list").reply(object{"data": []object{{"id": "turn", "status": "completed", "items": []object{{"id": "message", "type": "userMessage", "content": input}}}}})
	call := f.next("thread/images/read")
	var args object
	if json.Unmarshal(call.Params, &args) != nil || len(args) != 5 || args["threadId"] != tid || args["itemId"] != "message" || args["turnId"] != "turn" || args["index"] != float64(3) || args["sourceKey"] != "source" {
		t.Fatal("wrong native image index or binding")
	}
	call.reply(object{"url": url})
	page := <-done
	if !page.Valid() || len(page.Entries) != 1 || len(page.Entries[0].InputImages) != 1 || !bytes.Equal(page.Entries[0].InputImages[0].Data, bytesExpected) || len(f.calls) != 0 {
		t.Fatal("mismatched image read")
	}
}
