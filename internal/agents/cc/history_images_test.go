//go:build !windows

package cc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"os/exec"
	"slices"
	"testing"
	"testing/synctest"

	"tapit/protocol/session"
)

// A self-contained 1x1 PNG. No desktop, transcript files or image paths.
func historyPNG(t *testing.T) []byte {
	t.Helper()
	p, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHistoryInputImagesPrivateProjection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newHistoryFixture(t)
		result := f.read(t.Context(), 0, 20)
		job := f.take("history")
		if !job.InputImages {
			t.Fatal("missing local capability")
		}
		raw := historyPNG(t)
		v := f.v
		v.Key = job.Key
		for sequence, step := range []int{7, 6, 4, 4, 3, 2} {
			v.InputImage = &historyImageChunk{Step: step, Sequence: sequence, Size: len(raw), Data: raw, Media: "image/png"}
			// Verify the private JSON representation used on the Mod socket.
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			var wire event
			if err = json.Unmarshal(data, &wire); err != nil {
				t.Fatal(err)
			}
			if f.b.dispatch("/history/image", wire) == nil || f.b.dispatch("/history/image", wire) != nil {
				t.Fatal("missing or replayed chunk")
			}
		}
		source := session.Page{SessionID: chatID, Entries: []session.Entry{
			{Step: 2, Role: "user", Text: "<system-reminder>private</system-reminder>"},
			{Step: 3, Role: "assistant", Text: "no preview"},
			{Step: 4, Role: "user", Text: "caption"},
			{Step: 5, Role: "user", Text: "[Image]"},
			{Step: 6, Role: "user", Text: ""},
		}}
		f.finish(job, &source)
		got := <-result
		if got.err != nil || !got.page.Valid() || len(got.page.Entries) != 4 {
			t.Fatalf("invalid media page %v %+v", got.err, got.page)
		}
		for idx, count := range []int{0, 2, 0, 1} {
			items := got.page.Entries[idx].InputImages
			if len(items) != count {
				t.Fatal("wrong step", idx)
			}
			if count > 0 && (!bytes.Equal(items[0].Data, raw) || items[0].Name != "image-1.png") {
				t.Fatal("bad preview")
			}
		}
		if len(source.Entries[2].InputImages) != 0 || got.page.Entries[3].Text != "" || f.b.dispatch("/history/image", v) != nil {
			t.Fatal("shared, mutated or retired image slot")
		}
		wire, err := json.Marshal(got.page)
		if err != nil || bytes.Contains(wire, []byte("iVBOR")) || bytes.Contains(wire, []byte("image-1.png")) {
			t.Fatal("inline preview leaked onto public history wire")
		}
	})
}

func TestHistoryImageChunkOrderAndBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newHistoryFixture(t)
		result := f.read(t.Context(), 9, 2)
		job := f.take("history")
		raw := historyPNG(t)
		v := f.v
		v.Key = job.Key
		orig := historyImageChunk{Step: 8, Size: len(raw), Media: "image/png", Data: raw}
		for _, edit := range []func(*event){
			func(x *event) { x.Key = "other" },
			func(x *event) { x.SID = "other" },
			func(x *event) { x.Project = "other" },
			func(x *event) { x.InputImage.Step = 9 },
			func(x *event) { x.InputImage.Media = "image/jpeg" },
			func(x *event) { x.InputImage.Size = historyImageLimit + 1 },
			func(x *event) { x.InputImage.Offset = 1 },
			func(x *event) { x.InputImage.Sequence = 10 },
			func(x *event) {
				x.InputImage.Data = []byte("file:///some-file.png")
				x.InputImage.Size = len(x.InputImage.Data)
			},
		} {
			bad, part := v, orig
			bad.InputImage = &part
			edit(&bad)
			if f.b.dispatch("/history/image", bad) != nil {
				t.Fatal("unexpected payload accepted")
			}
		}
		part := orig
		part.Data = make([]byte, historyImageChunkBytes)
		copy(part.Data, raw)
		part.Size = len(part.Data) + len(raw)
		v.InputImage = &part
		if f.b.dispatch("/history/image", v) == nil || f.b.dispatch("/history/image", v) != nil {
			t.Fatal("bad first chunk")
		}
		part.Offset = len(part.Data)
		part.Data = raw
		part.Step = 7
		if f.b.dispatch("/history/image", v) != nil {
			t.Fatal("cross-row chunk")
		}
		part.Step = 8
		if f.b.dispatch("/history/image", v) == nil {
			t.Fatal("lost final chunk")
		}
		slot := f.b.engines[v.ID].history
		slot.images.total = historyPageLimit - len(raw) + 1
		part = orig
		part.Sequence = 1
		if f.b.dispatch("/history/image", v) != nil {
			t.Fatal("exceeded page limit")
		}
		f.finish(job, &session.Page{SessionID: chatID, Entries: []session.Entry{{Step: 8, Role: "user", Text: "hello"}}})
		got := <-result
		if got.err != nil || len(got.page.Entries) != 1 || len(got.page.Entries[0].InputImages) != 1 {
			t.Fatal("missing image", got.err)
		}
		data := got.page.Entries[0].InputImages[0].Data
		if len(data) != historyImageChunkBytes+len(raw) || !slices.Equal(data[historyImageChunkBytes:], raw) {
			t.Fatal("incorrect reassembly")
		}
	})
}

func TestDesktopHistoryImagesModSocket(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is unavailable")
	}
	_, b, v := isolatedScope(t, func(a *Adapter) { a.WriteRoot = ""; a.NativeCreate = false })
	// A valid, two-chunk PNG. The pixels and metadata are entirely synthetic.
	raw := image.NewGray(image.Rect(0, 0, 1200, 1024))
	var pixel uint32 = 1
	for i := range raw.Pix {
		pixel = 1664525*pixel + 1013904223
		raw.Pix[i] = byte(pixel >> 24)
	}
	var data bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&data, raw); err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(map[string]any{"socket": b.cfg.Socket, "project": b.cfg.Projects[0], "sid": v.SID, "id": v.ID, "data": data.Bytes()})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, "testdata/history_images.mjs")
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=/usr/bin:/bin"}
	cmd.Stdin = bytes.NewReader(input)
	done := make(chan historyResult, 1)
	go func() {
		page, e := b.History(t.Context(), session.History{SessionID: v.ID})
		done <- historyResult{page, e}
	}()
	if _, err := cmd.CombinedOutput(); err != nil {
		t.Fatal("offline image fixture", err)
	}
	got := <-done
	if got.err != nil || len(got.page.Entries) != 3 {
		t.Fatal("missing history", got.err)
	}
	last := got.page.Entries[2]
	if last.Text != "" || len(last.InputImages) != 1 || !bytes.Equal(last.InputImages[0].Data, data.Bytes()) {
		t.Fatal("the Mod's image did not reach its original row")
	}
}
