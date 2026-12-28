package protocol

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"tapit/protocol/message"
)

const uploadExample = "0123456789abcdef0123456789abcdef"

func TestExtensionNegotiationIsExplicit(t *testing.T) {
	host := Offer{
		Telemetry:   Group{1, []string{"step", "changes", "context"}},
		Attachments: Group{1, []string{"chunks"}},
		Push:        Group{1, []string{"apns", "fcm"}},
	}
	phone := Offer{
		Telemetry:   Group{1, []string{"changes", "context"}},
		Attachments: Group{2, []string{"chunks"}},
		Push:        Group{1, []string{"fcm"}},
	}
	o := Negotiate(host, phone)
	push := PushUnregister{Platform: "fcm", Token: "synthetic"}
	if !o.SupportsExtension(push) || !ClientOffer().SupportsExtension(push) {
		t.Fatal("push not negotiated")
	}
	for _, p := range []Payload{ContextRead{SessionID: "s"}, ChangesRead{SessionID: "s"},
		AttachmentChunk{SessionID: "s", AttachmentID: uploadExample, Data: []byte{0, 1}},
		AttachmentCancel{Project: "p", AttachmentID: uploadExample},
	} {
		if !o.SupportsExtension(p) || !ClientOffer().SupportsExtension(p) {
			t.Fatalf("missing active extension %T", p)
		}
	}
	if o.SupportsExtension(PushUnregister{Platform: "apns", Token: "abcd"}) ||
		o.SupportsExtension(AttachmentChunk{SessionID: "s", AttachmentID: "../demo", Data: []byte{0}}) ||
		o.SupportsExtension(TurnStep{Type: "tool", Tool: "search", Sequence: 1, StepID: "k", SessionID: "s", TurnID: "t", Status: "running"}) {
		t.Fatal("unnegotiated operation")
	}
}

func TestTelemetryPreservesAbsentMeasurements(t *testing.T) {
	zero := int64(0)
	limit := int64(1024)
	diff := "+example"
	valid := []Payload{
		TurnStep{SessionID: "s", TurnID: "t", StepID: "k", Sequence: 1, Type: "tool", Tool: "search", Status: "running"},
		TurnStep{SessionID: "s", TurnID: "t", StepID: "k", Sequence: 2, Type: "tool", Tool: "search", Status: "completed", DurationMS: &zero},
		TurnStep{SessionID: "s", TurnID: "t", StepID: "summary", Sequence: 3, Type: "summary", Summary: "Finished lookup", Status: "completed"},
		ContextRead{SessionID: "s"}, SessionContext{SessionID: "s", UsedTokens: &zero, LimitTokens: &limit},
		SessionContext{SessionID: "s", UsedTokens: &limit},
		ChangesRead{SessionID: "s"}, SessionChanges{SessionID: "s", Files: []ChangedFile{
			{Path: "demo.go", Kind: "update", Diff: &diff, Truncated: true}, {Path: "image.png", Kind: "add"},
		}, Next: "more"},
	}
	for _, p := range valid {
		roundTrip(t, p)
		_, ok := HostRequest(p, ClientOffer())
		if ok != strings.HasSuffix(p.Kind(), ".read") {
			t.Fatalf("unexpected telemetry request eligibility for %T", p)
		}
	}
	bad := []Payload{
		SessionContext{SessionID: "s", LimitTokens: &limit},
		SessionContext{SessionID: "s", UsedTokens: &zero, LimitTokens: &zero},
		TurnStep{SessionID: "s", TurnID: "t", StepID: "k", Sequence: 1, Type: "tool", Status: "running"},
		TurnStep{SessionID: "s", TurnID: "t", StepID: "k", Sequence: 1, Type: "tool", Tool: "lookup", Status: "running"},
		TurnStep{SessionID: "s", TurnID: "t", StepID: "k", Sequence: 1, Type: "summary", Tool: "lookup", Status: "completed"},
		SessionChanges{SessionID: "s", Files: []ChangedFile{{Path: "demo.go", Kind: "update", Truncated: true}}},
		SessionChanges{SessionID: "s", Files: []ChangedFile{}, Next: "cursor"},
	}
	for _, p := range bad {
		if p.Valid() {
			t.Fatalf("malformed %T", p)
		}
	}
}

func TestChunkStreamAcrossFrameLimit(t *testing.T) {
	original := bytes.Repeat([]byte("abcdefgh\n"), 50000)
	digest := sha256.Sum256(original)
	begin := AttachmentBegin{SessionID: "thread", AttachmentID: uploadExample, Name: "example.go", MediaType: "text/plain",
		Size: int64(len(original)), SHA256: hex.EncodeToString(digest[:])}
	roundTripAgent(t, "cc", begin)
	var reconstructed []byte
	for len(reconstructed) < len(original) {
		offset := len(reconstructed)
		end := min(offset+MaxChunkBytes, len(original))
		v := AttachmentChunk{SessionID: begin.SessionID, AttachmentID: begin.AttachmentID, Offset: int64(offset),
			Data: original[offset:end], Final: end == len(original)}
		got := roundTripAgent(t, "cc", v).(*AttachmentChunk)
		if !begin.Accepts(*got, int64(offset)) {
			t.Fatal("refused next chunk")
		}
		reconstructed = append(reconstructed, got.Data...)
		if begin.Accepts(v, int64(len(reconstructed))) {
			t.Fatal("repeated chunk")
		}
		got.Final = !got.Final
		if begin.Accepts(*got, int64(offset)) {
			t.Fatal("misplaced end")
		}
		v.SessionID = "different"
		if begin.Accepts(v, int64(offset)) {
			t.Fatal("overlapping session")
		}
	}
	if len(reconstructed) <= MaxBytes || sha256.Sum256(reconstructed) != digest {
		t.Fatal("changed file")
	}
	send := message.Send{SessionID: begin.SessionID, Text: "Review", Attachments: []string{begin.AttachmentID}}
	roundTripAgent(t, "cc", send)
	send.Attachments = append(send.Attachments, begin.AttachmentID)
	if send.Valid() {
		t.Fatal("duplicate attachment")
	}
	if (AttachmentChunk{SessionID: begin.SessionID, AttachmentID: begin.AttachmentID, Data: original}).Valid() {
		t.Fatal("oversized chunk")
	}
	begin.MediaType = "application/octet-stream"
	if !begin.Valid() {
		t.Fatal("binary uploads are supported")
	}
	begin.MediaType = "image/png"
	begin.Name = "../photo.png"
	if begin.Valid() {
		t.Fatal("file metadata used as path")
	}
}

func TestWakeOnlyCarriesAnonymousRouteAndEvent(t *testing.T) {
	route := strings.Repeat("0a", 16)
	for _, kind := range []string{"approval", "done"} {
		w := Wake{Route: route, Event: kind}
		raw, err := json.Marshal(w)
		if err != nil || string(raw) != `{"event":"`+kind+`","route":"`+route+`"}` {
			t.Fatal("unexpected fields")
		}
		var back Wake
		if json.Unmarshal(raw, &back) != nil || back != w {
			t.Fatal("wake did not round-trip")
		}
	}
	for _, bad := range []Wake{{"message", route}, {"approval", "thread-name"}, {"done", "test/file.go"}, {"done", ""}} {
		if _, err := json.Marshal(bad); err == nil {
			t.Fatal("invalid wake marshalled")
		}
	}
	for _, suffix := range []string{`,"token":"not-a-token"`, `,"title":"extra"`, `,"message":"extra"`,
		`,"session_id":"id"`, `,"route":null`, `,"Event":"done"`, `,"e\u0076ent":"done"`} {
		raw := `{"event":"done","route":"` + route + `"` + suffix + "}"
		if json.Unmarshal([]byte(raw), new(Wake)) == nil {
			t.Fatal("extra or conflicting wake data")
		}
	}
}

func TestPushRegistrationIsPrivateAndNegotiated(t *testing.T) {
	reg := PushRegister{Platform: "fcm", Token: "synthetic-device", Events: []string{"approval", "done"}}
	roundTrip(t, reg)
	roundTrip(t, PushUnregister{Platform: "fcm", Token: reg.Token})
	if _, ok := HostRequest(reg, Offer{}); ok {
		t.Fatal("unexpected dispatch")
	}
	if _, ok := any(Wake{}).(Payload); ok {
		t.Fatal("wake should not be a command")
	}
	if _, ok := HostRequest(reg, ClientOffer()); !ok {
		t.Fatal("push not negotiated")
	}
	if _, err := Decode([]byte(`{"v":1,"id":"p","type":"device.push.register","body":{"platform":"fcm","token":"sample","gateway_url":"https://example.org","events":["approval"]}}`)); err == nil {
		t.Fatal("phone cannot supply a gateway")
	}
	reg.Platform, reg.Token = "apns", "abcd"
	roundTrip(t, reg)
	for _, bad := range [][]string{nil, {"approval", "approval"}, {"anything"}} {
		reg.Events = bad
		if reg.Valid() {
			t.Fatal("malformed preferences")
		}
	}
}
