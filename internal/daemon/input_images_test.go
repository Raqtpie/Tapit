package daemon

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/session"
)

func testInputPNG(t *testing.T, width int) []byte {
	t.Helper()
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.NoCompression}
	if err := enc.Encode(&out, image.NewNRGBA(image.Rect(0, 0, width, width))); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

type inputRuntime struct {
	*uploadRuntime
	entries []session.Entry
}

func (a *inputRuntime) Capabilities() []string {
	return append(a.uploadRuntime.Capabilities(), "session.history")
}
func (a *inputRuntime) History(_ context.Context, q session.History) (session.Page, error) {
	return session.Page{SessionID: q.SessionID, Entries: a.entries}, nil
}
func (a *inputRuntime) MayReadFile(context.Context, string, string) bool {
	// History bytes never grant arbitrary workspace reads.
	return false
}

func imageConnection(t *testing.T, app *inputRuntime, offer protocol.Offer) (*tls.Conn, <-chan error) {
	t.Helper()
	reg := agents.Registry{prepareAdapter{name: "cc", runtime: app}, prepareAdapter{name: "agy", runtime: app}}
	c, done := pipeControl(t, t.Context(), "phone", replyStore{&stopStore{seen: map[string]bool{}}}, reg)
	controlRPC(t, c, "hello", "", protocol.DeviceHello{DeviceID: "phone", Offer: offer})
	return c, done
}

func TestInputImagesOverAuthenticatedStream(t *testing.T) {
	isolatedUploads(t)
	data := testInputPNG(t, 200)
	if len(data) <= session.BlockSize {
		t.Fatal("need multiple blocks")
	}
	item := session.InputImage{Name: "/untrusted/desktop/name.jpg", Data: data}
	app := &inputRuntime{uploadRuntime: &uploadRuntime{}, entries: []session.Entry{
		{Step: 1, Role: "user", InputImages: []session.InputImage{item, item}},
		{Step: 2, Role: "assistant", Text: "received"},
	}}
	c, _ := imageConnection(t, app, protocol.ClientOffer())
	history := func(conn *tls.Conn) session.Entry {
		t.Helper()
		p := controlRPC(t, conn, "history", "cc", protocol.SessionHistory{SessionID: "s"})
		rows, ok := p.(*session.Page)
		if !ok || !rows.Valid() || len(rows.Entries) != 2 || rows.Entries[1].Text != "received" {
			t.Fatal("missing transcript", p)
		}
		return rows.Entries[0]
	}
	e := history(c)
	if len(e.InputImages) != 0 || e.Text != "" || len(e.Files) != 1 || e.Files[0].URI != "tapit-image:///image-1.png" {
		t.Fatal("image-only projection", e)
	}
	ref := e.Files[0]
	q := session.FileRead{SessionID: "s", Ref: ref.ID}
	read := func(conn *tls.Conn, agent string, q session.FileRead, ok bool) session.FileBlock {
		t.Helper()
		raw := controlRPC(t, conn, "read", agent, q)
		got, sent := raw.(*session.FileBlock)
		if sent != ok {
			t.Fatal("unexpected file delivery", sent)
		}
		if !ok {
			return session.FileBlock{}
		}
		if !q.Matches(*got) || got.Name != "image-1.png" {
			t.Fatal("bad block")
		}
		return *got
	}
	wrong := q
	wrong.SessionID = "other"
	read(c, "cc", wrong, false)
	read(c, "agy", q, false)
	first := read(c, "cc", q, true)
	again := history(c)
	if !slices.Equal(again.Files, e.Files) {
		t.Fatal("refresh invalidated live ref")
	}
	q.Offset, q.Version = session.BlockSize, first.Version
	final := read(c, "cc", q, true)
	if !bytes.Equal(append(first.Data, final.Data...), data) {
		t.Fatal("mixed or dropped image blocks")
	}
	read(c, "cc", q, false)
	reopened, _ := imageConnection(t, app, protocol.ClientOffer())
	q.Version, q.Offset = "", 0
	read(reopened, "cc", q, false)
	if other := history(reopened); len(other.Files) != 1 || other.Files[0].ID == ref.ID {
		t.Fatal("cross-stream id reuse")
	}
	limited := protocol.ClientOffer()
	limited.Controls.Features = slices.DeleteFunc(limited.Controls.Features, func(v string) bool { return v == "session.file.read" })
	other, _ := imageConnection(t, app, limited)
	if row := history(other); row.Text != "[Image]" || len(row.Files) != 0 {
		t.Fatal("unnegotiated projection", row)
	}
	controlRPC(t, c, "reduce", "", protocol.DeviceHello{DeviceID: "phone", Offer: limited})
	controlRPC(t, c, "restore", "", protocol.DeviceHello{DeviceID: "phone", Offer: protocol.ClientOffer()})
	read(c, "cc", q, false)
	if row := history(c); len(row.Files) != 1 || row.Files[0].ID == q.Ref {
		t.Fatal("revoked reference returned")
	}
}

func TestInputImageFromPriorConfirmedUpload(t *testing.T) {
	isolatedUploads(t)
	data := testInputPNG(t, 6)
	app := &inputRuntime{uploadRuntime: &uploadRuntime{starts: make(chan session.Start, 1)}}
	c, done := imageConnection(t, app, protocol.ClientOffer())
	m, b := uploadSample(42, data)
	m.SessionID, b.SessionID = "", ""
	m.Project, b.Project = "test", "test"
	m.Name = "测试.png"
	if !controlRPC(t, c, "begin", "agy", m).(*session.Result).Accepted || !controlRPC(t, c, "chunk", "agy", b).(*session.Result).Accepted {
		t.Fatal("upload refused")
	}
	if _, ok := controlRPC(t, c, "start", "", session.Start{Agent: "agy", Project: "test", Text: "photo", Attachments: []string{m.AttachmentID}}).(*session.Snapshot); !ok {
		t.Fatal("not accepted")
	}
	start := <-app.starts
	if err := c.NetConn().Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	app.entries = []session.Entry{{Step: 1, Role: "user", Text: start.Text}}
	a, _ := imageConnection(t, app, protocol.ClientOffer())
	history := func(agent, sid string) []session.Reference {
		t.Helper()
		p := controlRPC(t, a, "history", agent, protocol.SessionHistory{SessionID: sid}).(*session.Page)
		return p.Entries[0].Files
	}
	if len(history("agy", "other")) != 0 || len(history("cc", "created")) != 0 {
		t.Fatal("copied text exposed another target")
	}
	refs := history("agy", "created")
	if len(refs) != 1 || !slices.Equal(refs, history("agy", "created")) {
		t.Fatal("upload not restored")
	}
	q := session.FileRead{SessionID: "created", Ref: refs[0].ID}
	body := controlRPC(t, a, "read", "agy", q).(*session.FileBlock)
	if !bytes.Equal(body.Data, data) || body.Name != "image-1.png" {
		t.Fatal("wrong cached image")
	}
	_, path, _ := strings.Cut(start.Text, attachmentHeading)
	if err := os.WriteFile(path, append(data, 'x'), 0600); err != nil {
		t.Fatal(err)
	}
	if len(history("agy", "created")) != 0 {
		t.Fatal("changed original was reissued")
	}
	if _, ok := controlRPC(t, a, "read", "agy", q).(*session.FileBlock); ok {
		t.Fatal("stale ref still readable")
	}
	cleanUploads(t.Context(), time.Now().Add(uploadLifetime+time.Second))
	checkUploadMissing(t, path)
}

func TestHistoryImagesAreSizedAndTypedByContents(t *testing.T) {
	isolatedUploads(t)
	im := image.NewGray(image.Rect(0, 0, 3, 3))
	var jpg, animation bytes.Buffer
	if jpeg.Encode(&jpg, im, nil) != nil || gif.Encode(&animation, im, nil) != nil {
		t.Fatal("encode samples")
	}
	webp, err := base64.StdEncoding.DecodeString("UklGRjIAAABXRUJQVlA4TCYAAAAvAoAAAEcgkE12o/z9cliYhZn/7DAoaiSFDV6hPfGEJyL6H6vLHw==")
	if err != nil {
		t.Fatal(err)
	}
	var table fileTable
	img := testInputPNG(t, 3)
	images := []session.InputImage{{Data: []byte("not a png")}, {Data: jpg.Bytes()}, {Data: img}, {Data: animation.Bytes()}, {Data: webp}}
	p := session.Page{SessionID: "s", Entries: []session.Entry{
		{Step: 1, Role: "user", Text: "example", InputImages: images},
		{Step: 2, Role: "user", InputImages: []session.InputImage{{Data: img[:12]}}},
		{Step: 3, Role: "user", InputImages: []session.InputImage{{Data: make([]byte, maxInputImage+1)}}},
	}}
	table.register("cc", &p)
	if !p.Valid() || p.Entries[1].Text != "[Image]" || p.Entries[2].Text != "[Image]" || len(p.Entries[0].Files) != 4 {
		t.Fatal("bad images damaged page")
	}
	for i, ext := range []string{".jpg", ".png", ".gif", ".webp"} {
		if !strings.HasSuffix(p.Entries[0].Files[i].URI, ext) {
			t.Fatal("wrong image format")
		}
	}
	inline := p.Entries[0].Files[1].ID
	budget := table.imageBytes
	for range 25 {
		p.Entries[0].InputImages = images
		table.register("cc", &p)
		if table.imageBytes != budget || len(table.byID) != 4 || inline != p.Entries[0].Files[1].ID {
			t.Fatal("duplicate storage")
		}
	}
	saved := bytes.Clone(img)
	img[0] = 0
	file, ok := table.read(t.Context(), "cc", nil, session.FileRead{SessionID: "s", Ref: inline})
	if !ok || !bytes.Equal(file.Data, saved) {
		t.Fatal("adapter mutation changed published bytes")
	}
}

func TestUnboundCachedImageNeverPublished(t *testing.T) {
	isolatedUploads(t)
	data := testInputPNG(t, 4)
	m, c := uploadSample(8, data)
	var table uploadTable
	if !table.begin("cc", m) || !table.chunk("cc", c) {
		t.Fatal("fixture issue")
	}
	b := table.take(t.Context(), "cc", "s", "", []string{m.AttachmentID}, "prompt")
	b.retain("cc", "") // host delivery ambiguous
	path := b[0].cache.path
	if _, ext := uploadedImage("cc", "s", path); ext != "" {
		t.Fatal("unconfirmed image published")
	}
	if _, ext := uploadedImage("cc", "s", filepath.Join(t.TempDir(), "photo.png")); ext != "" {
		t.Fatal("unregistered path published")
	}
	cleanUploads(t.Context(), time.Now().Add(uploadLifetime+time.Second))
	checkUploadMissing(t, path)
}

func TestImageTableBudgetsAndRemoval(t *testing.T) {
	isolatedUploads(t)
	data := testInputPNG(t, 10)
	p := session.Page{SessionID: "s", Entries: []session.Entry{{Step: 1, Role: "user", InputImages: []session.InputImage{{Data: data}}}}}
	var table fileTable
	table.register("cc", &p)
	ref := p.Entries[0].Files[0]
	p.SessionID = "second"
	p.Entries[0].InputImages = []session.InputImage{{Data: data}}
	table.register("cc", &p)
	if p.Entries[0].Files[0].ID == ref.ID || table.imageBytes != 2*len(data) {
		t.Fatal("mixed sessions")
	}
	table.forget("cc", "s")
	if table.imageBytes != len(data) || len(table.order) != 1 || table.byID[ref.ID] != nil {
		t.Fatal("wrong removal")
	}
	table.forget("cc", "")
	if table.imageBytes != 0 || len(table.order) != 0 || len(table.images) != 0 {
		t.Fatal("retained byte storage")
	}
	// Older entries lose metadata first. The page itself can always be encoded.
	p.Entries = []session.Entry{{Step: 1, Role: "user", InputImages: []session.InputImage{{Data: data}}}, {Step: 2, Role: "assistant", Text: strings.Repeat("X", protocol.MaxBytes-1600)}}
	table.register("agy", &p)
	if _, err := (protocol.Frame{ID: "reply", ReplyTo: "history", Body: p}).Encode(); err != nil || !p.Valid() || p.Entries[0].Text != "[Image]" {
		t.Fatal("image metadata broke large history page", err)
	}
}

func TestAssistantOutputHandles(t *testing.T) {
	for _, agent := range []string{"cc", "codex"} {
		data := testInputPNG(t, 20)
		widget := agent == "cc"
		want := "tapit-output:///generated-"
		if widget {
			data = []byte("<svg><text>Hello</text></svg>")
			want = "tapit-visual:///visual-"
		}
		var table fileTable
		register := func() session.Reference {
			p := session.Page{SessionID: "s", Entries: []session.Entry{{Step: 2, Role: "assistant", Outputs: []session.Output{{Data: data, Widget: widget}}}}}
			if !p.Valid() {
				t.Fatal("invalid native page")
			}
			table.register(agent, &p)
			if !p.Valid() || len(p.Entries[0].Files) != 1 || p.Entries[0].Outputs != nil || !strings.HasPrefix(p.Entries[0].Files[0].URI, want) {
				t.Fatal("missing opaque output")
			}
			return p.Entries[0].Files[0]
		}
		ref := register()
		if ref != register() {
			t.Fatal("handle changed on refresh")
		}
		q := session.FileRead{SessionID: "s", Ref: ref.ID}
		block, ok := table.read(t.Context(), agent, nil, q)
		if !ok || !bytes.Equal(block.Data, data) {
			t.Fatal("wrong bytes")
		}
		if _, ok := table.read(t.Context(), "other", nil, q); ok {
			t.Fatal("cross-agent read")
		}
		q.SessionID = "other"
		if _, ok := table.read(t.Context(), agent, nil, q); ok {
			t.Fatal("cross-thread read")
		}
		table.forget(agent, "s")
		q.SessionID = "s"
		if _, ok := table.read(t.Context(), agent, nil, q); ok || table.imageBytes != 0 {
			t.Fatal("stale output")
		}
	}
}
