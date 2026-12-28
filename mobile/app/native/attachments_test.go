package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"

	"tapit/internal/security"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

const fileID = "0123456789abcdef0123456789abcdef"

// Drive the same JSON dispatch as the app, over an isolated mutual-TLS pipe.
// The final command can refer to only the ID; all bytes travel in chunks.
func TestAttachmentMobileJSONExchange(t *testing.T) {
	p := openFollowPeer(t)
	p.phone.wire.agents["codex"] = protocol.HostOffer([]string{
		"agent.route", "attachment.chunks", "attachment.steer", "session.start", "message.send", "message.steer", "permission.start",
		"message.model", "message.effort", "model.fast",
	})
	handle := t.Name()
	links.Store(handle, p.phone)
	t.Cleanup(func() { drop(handle) })
	type reply struct {
		obj object
		err error
	}
	send := func(agent string, q protocol.Payload) {
		t.Helper()
		data, e := json.Marshal(q)
		if e != nil {
			t.Fatal(e)
		}
		done := make(chan reply, 1)
		go func() {
			response, err := dispatch(command{Op: "request", Handle: handle, Kind: q.Kind(), Agent: agent, Body: data})
			done <- reply{response, err}
		}()
		packet, e := security.Read(p.conn)
		if e != nil {
			t.Fatal(e)
		}
		request, e := protocol.Decode(packet)
		if e != nil || request.Agent != agent || !reflect.DeepEqual(request.Body, q) {
			t.Fatal(q.Kind(), "changed in native bridge", e)
		}
		p.write(protocol.Frame{ID: "response-" + request.ID, ReplyTo: request.ID, Body: session.Result{Accepted: true, Code: "submitted"}})
		res := <-done
		body, ok := res.obj["body"].(*session.Result)
		if res.err != nil || res.obj["type"] != "session.result" || !ok || !body.Accepted || body.Code != "submitted" {
			t.Fatal(q.Kind(), "missing matching receipt", res.err)
		}
	}
	payload := bytes.Repeat([]byte{255, 0, 17, 8, 92, 34}, 44000)
	sum := sha256.Sum256(payload)
	start := &protocol.AttachmentBegin{Project: "p", AttachmentID: fileID, Name: "报告 7.pdf", MediaType: "application/pdf", Size: int64(len(payload)), SHA256: hex.EncodeToString(sum[:])}
	send("codex", start)
	for i := 0; i < len(payload); i += protocol.MaxChunkBytes {
		end := min(len(payload), i+protocol.MaxChunkBytes)
		send("codex", &protocol.AttachmentChunk{Project: "p", AttachmentID: fileID, Data: payload[i:end], Offset: int64(i), Final: end == len(payload)})
	}
	fast := true
	send("", &session.Start{Agent: "codex", Project: "p", Permission: "on-request", Text: "Review", Attachments: []string{fileID}, Model: "m", Effort: "high", Fast: &fast})
	start.Project, start.SessionID, start.AttachmentID = "", "s", "a"+fileID[1:]
	send("codex", start)
	send("codex", &protocol.AttachmentCancel{SessionID: "s", AttachmentID: start.AttachmentID})
	next := []byte("one more file")
	sum = sha256.Sum256(next)
	start.Name, start.MediaType = "示例.txt", "text/plain"
	start.Size, start.SHA256 = int64(len(next)), hex.EncodeToString(sum[:])
	start.AttachmentID = "b" + fileID[1:]
	send("codex", start)
	send("codex", &protocol.AttachmentChunk{SessionID: "s", AttachmentID: start.AttachmentID, Data: next, Final: true})
	send("codex", &message.Send{SessionID: "s", Attachments: []string{start.AttachmentID}, Text: "Next"})
	start.AttachmentID = "c" + fileID[1:]
	send("codex", start)
	send("codex", &protocol.AttachmentChunk{SessionID: "s", AttachmentID: start.AttachmentID, Data: next, Final: true})
	send("codex", &message.Steer{SessionID: "s", TurnID: "t", Text: "See file", Attachments: []string{start.AttachmentID}})
}

func TestUploadCapabilityWithdrawalRefusesBeforeIO(t *testing.T) {
	link := &link{}
	link.wire.agents = map[string]protocol.Offer{
		"cc":    protocol.HostOffer([]string{"agent.route", "message.send", "session.start"}),
		"other": protocol.HostOffer([]string{"agent.route", "message.send", "session.start", "attachment.chunks"}),
	}
	begin := &protocol.AttachmentBegin{SessionID: "s", Name: "demo", MediaType: "application/octet-stream", AttachmentID: fileID, Size: 1,
		SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	for _, frame := range []protocol.Frame{
		{ID: "begin", Agent: "cc", Body: begin},
		{ID: "chunk", Agent: "cc", Body: &protocol.AttachmentChunk{SessionID: "s", AttachmentID: fileID, Data: []byte{1}, Final: true}},
		{ID: "cancel", Agent: "cc", Body: &protocol.AttachmentCancel{SessionID: "s", AttachmentID: fileID}},
		{ID: "draft", Body: &session.Start{Agent: "cc", Project: "p", Text: "first", Attachments: []string{fileID}}},
		{ID: "steer", Agent: "cc", Body: &message.Steer{SessionID: "s", TurnID: "t", Text: "See file", Attachments: []string{fileID}}},
		{ID: "send", Agent: "cc", Body: &message.Send{SessionID: "s", Text: "next", Attachments: []string{fileID}}},
	} {
		if _, err := link.exchange(frame); err != errNotNegotiated || link.broken {
			t.Fatalf("%s dropped connection: %v", frame.ID, err)
		}
	}
}
