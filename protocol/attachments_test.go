package protocol

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"tapit/protocol/message"
	"tapit/protocol/session"
)

func testUpload() AttachmentBegin {
	return AttachmentBegin{
		Project: "p", AttachmentID: uploadExample, Name: "分析资料 1.pdf",
		Size: 1, MediaType: "application/pdf", SHA256: strings.Repeat("abcd", 16),
	}
}

func TestAttachmentMetadataAndScope(t *testing.T) {
	begin := testUpload()
	for _, kind := range []string{"application/pdf", "application/octet-stream", "image/jpeg", "text/markdown", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "video/mp4"} {
		begin.MediaType = kind
		if !begin.Valid() {
			t.Fatal(kind)
		}
	}
	for _, kind := range []string{"", "text", "image/*", "*/*", "image/jpeg; charset=utf-8", "a//b", "a/b\n"} {
		begin.MediaType = kind
		if begin.Valid() {
			t.Fatalf("bad media type %q", kind)
		}
	}
	begin = testUpload()
	for _, name := range []string{"", ".", "..", "file.", "x:y", "a/b", "a\\b", "a\nb", "a\tb", "evil\u202etxt", "x\u2029y", " a", "abc ", strings.Repeat("é", 128)} {
		begin.Name = name
		if begin.Valid() {
			t.Fatalf("bad file label %q", name)
		}
	}
	begin = testUpload()
	for _, digest := range []string{"", strings.Repeat("g", 64), strings.Repeat("e", 65)} {
		begin.SHA256 = digest
		if begin.Valid() {
			t.Fatal("malformed SHA256")
		}
	}
	begin = testUpload()
	for _, v := range []int64{-1, 0, 1, MaxUploadBytes, MaxUploadBytes + 1} {
		begin.Size = v
		if begin.Valid() != (v > 0 && v <= MaxUploadBytes) {
			t.Fatal("wrong size limit", v)
		}
	}
	begin = testUpload()
	block := AttachmentChunk{Project: "p", AttachmentID: begin.AttachmentID, Data: []byte{1}, Final: true}
	cancel := AttachmentCancel{Project: "p", AttachmentID: begin.AttachmentID}
	if !begin.Accepts(block, 0) || !cancel.Valid() {
		t.Fatal("valid draft target")
	}
	for _, pair := range [][2]string{{"", ""}, {"p", "s"}, {"\n", ""}, {"", " "}} {
		begin.Project, begin.SessionID = pair[0], pair[1]
		block.Project, block.SessionID = pair[0], pair[1]
		cancel.Project, cancel.SessionID = pair[0], pair[1]
		if begin.Valid() || block.Valid() || cancel.Valid() {
			t.Fatal("ambiguous upload target")
		}
	}
	begin = testUpload()
	for _, pair := range [][2]string{{"other", ""}, {"", "p"}} {
		block.Project, block.SessionID = pair[0], pair[1]
		if !block.Valid() || begin.Accepts(block, 0) {
			t.Fatal("upload crossed destinations")
		}
	}
	block.Project, block.SessionID = "p", ""
	block.Offset = MaxUploadBytes
	if block.Valid() {
		t.Fatal("chunk over the total upload limit")
	}
}

func TestAttachmentIdentifiersAndFinalMessage(t *testing.T) {
	begin := testUpload()
	block := AttachmentChunk{Project: begin.Project, Data: []byte("A"), Final: true}
	cancel := AttachmentCancel{Project: begin.Project}
	first := session.Start{Agent: "codex", Project: begin.Project, Text: "review"}
	next := message.Send{SessionID: "s", Text: "review"}
	for _, id := range []string{"", "../x", strings.Repeat("A", 32), strings.Repeat("x", 32), uploadExample + "1", uploadExample[1:]} {
		begin.AttachmentID, block.AttachmentID, cancel.AttachmentID = id, id, id
		first.Attachments, next.Attachments = []string{id}, []string{id}
		if begin.Valid() || block.Valid() || cancel.Valid() || first.Valid() || next.Valid() {
			t.Fatal("bad attachment identifier", id)
		}
	}
	ids := make([]string, MaxAttachments+1)
	for n := range ids {
		ids[n] = fmt.Sprintf("%032x", n)
	}
	for n := 0; n <= len(ids); n++ {
		first.Attachments, next.Attachments = ids[:n], ids[:n]
		want := n > 0 && n <= MaxAttachments
		if first.Valid() != want || next.Valid() != want {
			t.Fatal("wrong file count", n)
		}
	}
	first.Attachments, next.Attachments = []string{ids[0], ids[0]}, []string{ids[0], ids[0]}
	if first.Valid() || next.Valid() {
		t.Fatal("repeated attachment")
	}
	next.Attachments = ids[:1]
	next.Suggestion = "a"
	if next.Valid() {
		t.Fatal("suggestion accepted an attachment")
	}
	next.Suggestion = ""
	first.Attachments = ids[:1]
	first.Text, next.Text = "", ""
	if first.Valid() || next.Valid() {
		t.Fatal("missing display text")
	}
}

func TestAttachmentNegotiationRequiresAgentAndDestination(t *testing.T) {
	begin := testUpload()
	for _, project := range []string{"p", ""} {
		action, wrong, destination := "session.start", "message.send", ""
		var send Payload = session.Start{Agent: "cc", Project: project, Text: "first", Attachments: []string{begin.AttachmentID}}
		if project == "" {
			action, wrong, destination = wrong, action, "s"
			send = message.Send{SessionID: destination, Text: "next", Attachments: []string{begin.AttachmentID}}
		}
		begin.Project, begin.SessionID = project, destination
		offer := Negotiate(HostOffer([]string{"agent.route", "attachment.chunks", action}), ClientOffer())
		for _, q := range []Payload{begin,
			AttachmentChunk{Project: project, SessionID: destination, AttachmentID: begin.AttachmentID, Data: []byte{1}, Final: true},
			AttachmentCancel{Project: project, SessionID: destination, AttachmentID: begin.AttachmentID}, send,
		} {
			agent := "cc"
			if q.Kind() == "session.start" {
				agent = ""
			}
			frame := roundTripAgent(t, agent, q)
			if agent != "" {
				for _, body := range []Payload{q, frame} {
					if _, err := (Frame{ID: "1", Body: body}).Encode(); err == nil {
						t.Fatal("missing route", body.Kind())
					}
				}
			}
			for _, caps := range [][]string{{"agent.route", action}, {"attachment.chunks", action}, {"attachment.chunks", "agent.route", wrong}} {
				if _, ok := HostRequest(frame, HostOffer(caps)); ok {
					t.Fatal("unnegotiated upload", q.Kind(), caps)
				}
			}
			local, ok := HostRequest(frame, offer)
			if !ok {
				t.Fatal("matching target denied", q.Kind())
			}
			reply, ok := HostReply(local, session.Result{Accepted: true, Code: "submitted"}, offer)
			if !ok {
				t.Fatal("reply refused", q.Kind())
			}
			if _, ok := ClientReply(local, reply, offer); !ok {
				t.Fatal("client refused reply", q.Kind())
			}
		}
	}
}

func TestAttachmentLocalImagesNeverOnWire(t *testing.T) {
	for _, body := range []Payload{
		message.Steer{Text: "steer", SessionID: "s", TurnID: "t", LocalImages: []string{"/local.png"}},
		message.Send{Text: "next", SessionID: "s", LocalImages: []string{"/local.png"}},
		session.Start{Agent: "cc", Text: "first", Project: "p", LocalImages: []string{"/local.png"}},
	} {
		b, e := json.Marshal(body)
		if e != nil || bytes.Contains(b, []byte("local.png")) {
			t.Fatal("local-only value leaked", body.Kind())
		}
		if _, ok := HostRequest(body, ClientOffer()); ok {
			t.Fatal("local-only input accepted in dispatch", body.Kind())
		}
		if _, e := (Frame{ID: "1", Body: body}).Encode(); e == nil {
			t.Fatal("local-only input encoded", body.Kind())
		}
	}
	for _, raw := range []string{
		`{"v":1,"agent":"cc","id":"1","type":"message.send","body":{"session_id":"s","text":"x","local_images":["/tmp/a"]}}`,
		`{"v":1,"id":"1","type":"session.start","body":{"agent":"cc","project":"p","text":"x","local_images":["/tmp/a"]}}`,
		`{"v":1,"id":"1","type":"message.send.attachments","body":{"session_id":"s","attachments":["a"]}}`,
		`{"v":1,"id":"1","type":"attachment.cancel","body":{"project":"p","attachment_id":"0123456789abcdef0123456789abcdef"}}`,
	} {
		if _, e := Decode([]byte(raw)); e == nil {
			t.Fatal("bad upload request decoded")
		}
	}
}

func TestSteerUploadRequiresNegotiationAndBoundRoute(t *testing.T) {
	v := message.Steer{SessionID: "s", TurnID: "active", Text: "consider", Attachments: []string{uploadExample}}
	caps := []string{"agent.route", "message.send", "message.steer", "attachment.chunks", "attachment.steer"}
	if _, ok := HostRequest(v, HostOffer(caps)); !ok {
		t.Fatal("negotiated steer denied")
	}
	for i, c := range caps {
		subset := append(append([]string{}, caps[:i]...), caps[i+1:]...)
		if _, ok := HostRequest(v, HostOffer(subset)); ok {
			t.Fatalf("accepted without %s", c)
		}
	}
	if _, err := (Frame{ID: "x", Body: v}).Encode(); err == nil {
		t.Fatal("unrouted attachment accepted")
	}
	for _, ids := range [][]string{{uploadExample, uploadExample}, {"path/to/a.jpg"}, {}} {
		v.Attachments = ids
		if v.Valid() {
			t.Fatal("invalid references accepted")
		}
	}
	v.Attachments = nil
	if _, ok := HostRequest(v, HostOffer([]string{"message.steer"})); !ok {
		t.Fatal("plain steering regressed")
	}
}
