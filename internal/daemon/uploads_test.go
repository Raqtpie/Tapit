package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	repo "tapit/internal/storage/repository"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Keep even the cache sweeper in an empty per-test OS cache.
func isolatedUploads(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CACHE_HOME", base)
	t.Setenv("LocalAppData", base)
	root, err := os.UserCacheDir()
	if err != nil || !strings.HasPrefix(root, base) {
		t.Fatal("expected isolated user cache")
	}
}

func uploadSample(n int, data []byte) (protocol.AttachmentBegin, protocol.AttachmentChunk) {
	id := fmt.Sprintf("%032x", n)
	q := protocol.AttachmentBegin{SessionID: "s", AttachmentID: id, Name: "报告 1.pdf", MediaType: "application/pdf", Size: int64(len(data)), SHA256: fmt.Sprintf("%X", sha256.Sum256(data))}
	return q, protocol.AttachmentChunk{SessionID: "s", AttachmentID: id, Data: data, Final: true}
}

type uploadRuntime struct {
	agents.Runtime
	starts chan session.Start
	sends  chan message.Send
	steers chan message.Steer
	err    error
}

func (*uploadRuntime) Capabilities() []string {
	return []string{"message.send", "message.steer", "session.start", "message.model", "message.effort", "permission.start", "model.fast"}
}
func (*uploadRuntime) Close() error                                     { return nil }
func (a *uploadRuntime) Steer(_ context.Context, q message.Steer) error { a.steers <- q; return a.err }
func (a *uploadRuntime) Send(_ context.Context, v message.Send) error   { a.sends <- v; return a.err }
func (a *uploadRuntime) Start(_ context.Context, v session.Start) (session.Info, error) {
	a.starts <- v
	return session.Info{ID: "created", Project: v.Project}, a.err
}

func TestUploadControlStream(t *testing.T) {
	isolatedUploads(t)
	r := &uploadRuntime{starts: make(chan session.Start, 4), sends: make(chan message.Send, 4)}
	var reg agents.Registry
	for _, name := range []string{"cc", "agy", "codex", "other"} {
		reg = append(reg, prepareAdapter{name: name, runtime: r})
	}
	connect := func(device string, offer protocol.Offer) (*tls.Conn, <-chan error) {
		c, done := pipeControl(t, t.Context(), device, replyStore{&stopStore{seen: map[string]bool{}}}, reg)
		reply := controlRPC(t, c, "hello", "", protocol.DeviceHello{DeviceID: device, Offer: offer}).(*protocol.DeviceSnapshot)
		for _, a := range reply.Agents {
			want := a.Name != "other" && offer.Has("attachments", "chunks")
			if a.Offer.Has("attachments", "chunks") != want {
				t.Fatal("wrong capability", a.Name)
			}
		}
		return c, done
	}
	a, done := connect("phone1", protocol.ClientOffer())
	b, _ := connect("phone2", protocol.ClientOffer())
	reduced := protocol.ClientOffer()
	reduced.Attachments = protocol.Group{}
	noUpload, _ := connect("limited", reduced)
	n := 0
	command := func(c *tls.Conn, agent string, v protocol.Payload, ok bool) {
		t.Helper()
		n++
		rc := controlRPC(t, c, fmt.Sprintf("q%d", n), agent, v).(*session.Result)
		if rc.Accepted != ok || ok && rc.Code != "submitted" || !ok && rc.Code != "not_available" {
			t.Fatalf("%s: %s %+v", agent, v.Kind(), rc)
		}
	}
	raw := bytes.Repeat([]byte("文"), 50000)
	meta, full := uploadSample(1, raw)
	send := message.Send{SessionID: "s", Text: "read", Model: "gpt", Effort: "medium", Attachments: []string{meta.AttachmentID}}
	command(noUpload, "cc", meta, false)
	command(a, "other", meta, false)
	command(a, "cc", meta, true)
	command(a, "cc", meta, false)
	command(a, "cc", send, false)
	first := full
	first.Data, first.Final = raw[:protocol.MaxChunkBytes], false
	command(a, "cc", first, true)
	command(a, "cc", first, false)
	last := full
	last.Data, last.Offset = raw[protocol.MaxChunkBytes:], protocol.MaxChunkBytes
	command(a, "agy", last, false)
	command(b, "cc", last, false)
	command(a, "cc", last, true)
	command(a, "cc", last, false)
	command(b, "cc", send, false)
	command(a, "agy", send, false)
	wrong := send
	wrong.SessionID = "other"
	command(a, "cc", wrong, false)
	command(a, "cc", send, true)
	command(a, "cc", send, false)
	if len(r.sends) != 1 {
		t.Fatal("unexpected sends", len(r.sends))
	}
	got := <-r.sends
	path, ok := strings.CutPrefix(got.Text, send.Text+attachmentHeading)
	if !ok || filepath.Base(path) != meta.Name || !strings.HasPrefix(path, uploadCache(false)+string(os.PathSeparator)) || len(got.Attachments)+len(got.LocalImages) != 0 || got.Effort != send.Effort || got.Model != send.Model {
		t.Fatal("invalid send projection")
	}
	checkUploadBytes(t, path, raw)

	var img bytes.Buffer
	if png.Encode(&img, image.NewNRGBA(image.Rect(0, 0, 2, 2))) != nil {
		t.Fatal("sample png")
	}
	var ids []string
	for j, data := range [][]byte{img.Bytes(), []byte("not an image")} {
		m, c := uploadSample(10+j, data)
		m.SessionID, c.SessionID = "", ""
		m.Project, c.Project = "p", "p"
		m.MediaType, m.Name = "image/png", "same.png"
		command(a, "codex", m, true)
		command(a, "codex", c, true)
		ids = append(ids, m.AttachmentID)
	}
	fast := true
	start := session.Start{Agent: "codex", Project: "p", Text: "show", Attachments: ids, Model: "gpt", Effort: "medium", Fast: &fast, Permission: "on-request"}
	moved := start
	moved.Project = "other"
	command(a, "", moved, false)
	resp := controlRPC(t, a, "create", "", start)
	if _, ok := resp.(*session.Snapshot); !ok || len(r.starts) != 1 {
		t.Fatalf("unexpected start %+v", resp)
	}
	started := <-r.starts
	paths := strings.Split(strings.TrimPrefix(started.Text, start.Text+attachmentHeading), "\n")
	if len(paths) != 2 || paths[0] == paths[1] || len(started.Attachments) != 0 || !slices.Equal(started.LocalImages, []string{paths[0]}) ||
		started.Fast == nil || !*started.Fast || started.Permission != start.Permission || started.Model != start.Model || started.Effort != start.Effort {
		t.Fatal("invalid structured start")
	}
	checkUploadBytes(t, paths[0], img.Bytes())
	checkUploadBytes(t, paths[1], []byte("not an image"))
	staging, _ := uploadSample(90, []byte("pending"))
	command(a, "agy", staging, true)
	if err := a.NetConn().Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("peer leaked")
	}
	dirs, err := os.ReadDir(uploadCache(false))
	if err != nil || len(dirs) != 3 {
		t.Fatal("connection close must only drop staging", err, len(dirs))
	}
	checkUploadBytes(t, path, raw)
	cleanUploads(t.Context(), time.Now().Add(uploadLifetime+time.Minute))
	for _, p := range append(paths, path) {
		checkUploadMissing(t, p)
	}
}

func checkUploadMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("file retained, stat=%v", err)
	}
}
func checkUploadBytes(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("wrong file size %d, err=%v", len(got), err)
	}
}

func TestUploadExpiryRevalidationAndLimits(t *testing.T) {
	isolatedUploads(t)
	var table uploadTable
	defer table.close()
	data := []byte("sample")
	begin := func(n int) (protocol.AttachmentBegin, protocol.AttachmentChunk, string) {
		t.Helper()
		m, c := uploadSample(n, data)
		if !table.begin("cc", m) {
			t.Fatal("begin", n)
		}
		return m, c, table.files[m.AttachmentID].cache.path
	}
	m, c, path := begin(1)
	c.Data = []byte("broken")
	if table.chunk("cc", c) || table.begin("cc", m) {
		t.Fatal("hash mismatch or replay accepted")
	}
	checkUploadMissing(t, path)
	m, c, path = begin(2)
	if !table.chunk("cc", c) {
		t.Fatal("chunk")
	}
	cancel := protocol.AttachmentCancel{SessionID: "s", AttachmentID: m.AttachmentID}
	if table.cancel("agy", cancel) || !table.cancel("cc", cancel) || table.cancel("cc", cancel) {
		t.Fatal("bad cancel")
	}
	checkUploadMissing(t, path)
	_, _, path = begin(3)
	table.expire(time.Now().Add(uploadIdle))
	checkUploadMissing(t, path)
	_, _, path = begin(4)
	table.reconcile(nil)
	checkUploadMissing(t, path)
	m, c, path = begin(5)
	if !table.chunk("cc", c) {
		t.Fatal("chunk")
	}
	if err := os.WriteFile(path, []byte("tamper"), 0600); err != nil {
		t.Fatal(err)
	}
	if table.take(t.Context(), "cc", "s", "", []string{m.AttachmentID}, "prompt") != nil {
		t.Fatal("changed file used")
	}
	checkUploadMissing(t, path)
	m, c, path = begin(6)
	if !table.chunk("cc", c) {
		t.Fatal("chunk")
	}
	if table.take(t.Context(), "cc", "s", "", []string{m.AttachmentID}, strings.Repeat("x", 16384)) != nil {
		t.Fatal("oversized prompt")
	}
	checkUploadMissing(t, path)
	m, c, path = begin(7)
	if !table.chunk("cc", c) {
		t.Fatal("chunk")
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if table.take(t.Context(), "cc", "s", "", []string{m.AttachmentID}, "prompt") != nil {
		t.Fatal("inode replacement")
	}
	checkUploadBytes(t, path, data)
	cleanUploads(t.Context(), time.Now().Add(48*time.Hour))
	checkUploadBytes(t, path, data)
	checkUploadBytes(t, path+".saved", data)
	m, _ = uploadSample(8, data)
	m.Size = protocol.MaxUploadBytes
	if !table.begin("cc", m) {
		t.Fatal("large begin")
	}
	other, _ := uploadSample(9, data)
	if table.begin("cc", other) {
		t.Fatal("combined upload limit")
	}
	table.close()
	for i := range protocol.MaxAttachments {
		begin(10 + i)
	}
	if table.begin("cc", other) {
		t.Fatal("count limit")
	}
}

func TestUploadHostDeliveryAndClaim(t *testing.T) {
	isolatedUploads(t)
	for i, tc := range []struct {
		failure         error
		revoked, retain bool
	}{
		{nil, true, false}, {agents.ErrTurnBusy, false, false}, {agents.ErrPromptNotSubmitted, false, false}, {errors.New("connection lost"), false, true}, {nil, false, true},
	} {
		r := &uploadRuntime{err: tc.failure, sends: make(chan message.Send, 1)}
		reg := agents.Registry{prepareAdapter{name: "agy", runtime: r}}
		store := &stopStore{seen: map[string]bool{}, revoked: tc.revoked}
		m, c := uploadSample(i+1, []byte("sample"))
		var table uploadTable
		if !table.begin("agy", m) || !table.chunk("agy", c) {
			t.Fatal("transfer")
		}
		path := table.files[m.AttachmentID].cache.path
		q := hostRequest{Agent: "agy", ID: "send", uploads: &table, Body: &message.Send{SessionID: "s", Attachments: []string{m.AttachmentID}, Text: "describe"}}
		rc := deviceReply(t.Context(), store, repo.Link{}, q, reg).(session.Result)
		if rc.Accepted != (tc.failure == nil && !tc.revoked) || (len(r.sends) == 0) != tc.revoked {
			t.Fatal("bad receipt", i, rc)
		}
		table.close()
		if tc.retain {
			checkUploadBytes(t, path, c.Data)
		} else {
			checkUploadMissing(t, path)
		}
	}
}

func TestSteerConsumesOnlyTheOriginalSessionUpload(t *testing.T) {
	isolatedUploads(t)
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewNRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	for _, agent := range []string{"codex", "cc", "agy"} {
		t.Run(agent, func(t *testing.T) {
			r := &uploadRuntime{steers: make(chan message.Steer, 2), sends: make(chan message.Send, 2)}
			reg := agents.Registry{prepareAdapter{name: agent, runtime: r}}
			db := &stopStore{seen: map[string]bool{}}
			var table uploadTable
			defer table.close()
			for j, failure := range []error{nil, agents.ErrPromptNotSubmitted, errors.New("receipt lost")} {
				r.err = failure
				m, c := uploadSample(10+j, img.Bytes())
				m.Name, m.MediaType = "截图.png", "image/png"
				if !table.begin(agent, m) || !table.chunk(agent, c) {
					t.Fatal("transfer")
				}
				path := table.files[m.AttachmentID].cache.path
				q := &message.Steer{SessionID: "wrong", TurnID: "bound", Text: "look", Attachments: []string{m.AttachmentID}}
				call := func() session.Result {
					return deviceReply(t.Context(), db, repo.Link{}, hostRequest{Agent: agent, ID: fmt.Sprint("id", j), uploads: &table, Body: q}, reg).(session.Result)
				}
				if call().Accepted || len(r.steers) != 0 {
					t.Fatal("cross-session steer")
				}
				q.SessionID = "s"
				res := call()
				if res.Accepted != (failure == nil) || len(r.steers) != 1 || len(r.sends) != 0 || call().Accepted {
					t.Fatal("bad submit or duplicate", res)
				}
				host := <-r.steers
				if host.Text != "look"+attachmentHeading+path || host.TurnID != "bound" || host.SessionID != "s" || host.Attachments != nil {
					t.Fatal("bad handoff")
				}
				if agent == "codex" && !slices.Equal(host.LocalImages, []string{path}) || agent != "codex" && len(host.LocalImages) > 0 {
					t.Fatal("incorrect image representation")
				}
				if failure == agents.ErrPromptNotSubmitted {
					checkUploadMissing(t, path)
				} else {
					checkUploadBytes(t, path, c.Data)
				}
			}
		})
	}
}
