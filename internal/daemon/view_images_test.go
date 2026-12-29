package daemon

import (
	"bytes"
	"image/jpeg"
	"strings"
	"tapit/protocol/session"
	"testing"
)

func TestViewPreviewIsScopedAndBounded(t *testing.T) {
	original := testInputPNG(t, 512)
	for _, a := range []string{"codex", "cc", "agy"} {
		table := &fileTable{}
		makePage := func() session.Page {
			page := session.Page{SessionID: "s", Entries: []session.Entry{{Step: 1, Role: "assistant", Process: &session.Process{Kind: "view", Viewed: 2}, Outputs: []session.Output{{Data: original}, {Data: []byte("not an image")}}}}}
			table.register(a, &page)
			return page
		}
		page := makePage()
		e := page.Entries[0]
		if !page.Valid() || len(e.Files) != 1 || len(e.Process.Previews) != 1 || len(e.Outputs) != 0 || !strings.HasPrefix(e.Files[0].URI, "tapit-view:///") {
			t.Fatal("image not scoped", a)
		}
		thumb := e.Process.Previews[0]
		if !strings.HasPrefix(thumb.URI, "tapit-thumb:///") || thumb.ID == e.Files[0].ID {
			t.Fatal("thumbnail scope")
		}
		q := session.FileRead{SessionID: "s", Ref: thumb.ID}
		block, ok := table.read(t.Context(), a, nil, q)
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(block.Data))
		if !ok || err != nil || cfg.Width != 256 || cfg.Height != 256 || len(block.Data) >= len(original) {
			t.Fatal("preview")
		}
		q.Ref = e.Files[0].ID
		block, ok = table.read(t.Context(), a, nil, q)
		if !ok || !bytes.Equal(block.Data, original[:len(block.Data)]) || block.Size != int64(len(original)) {
			t.Fatal("changed original")
		}
		if _, ok := table.read(t.Context(), "wrong", nil, q); ok {
			t.Fatal("cross agent")
		}
		q.SessionID = "other"
		if _, ok := table.read(t.Context(), a, nil, q); ok {
			t.Fatal("cross session")
		}
		fresh := makePage().Entries[0]
		if fresh.Process.Previews[0] != thumb || fresh.Files[0] != e.Files[0] || len(table.byID) != 2 {
			t.Fatal("duplicate cache")
		}
	}
}
