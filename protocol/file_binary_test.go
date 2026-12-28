package protocol

import (
	"bytes"
	"testing"

	"tapit/protocol/session"
)

func TestBinaryFileChunkRoundTripAndValidation(t *testing.T) {
	payload := bytes.Repeat([]byte{0xde, 0xad, 0xbe, 0xef}, session.StreamChunkSize/4)
	for _, flag := range []byte{BinaryFlagMore, BinaryFlagFinal} {
		in := BinaryFileChunk{ReplyTo: "req-123", Offset: 1 << 20, Flags: flag, Data: payload}
		raw, err := EncodeBinaryFileChunk(in)
		if err != nil {
			t.Fatalf("encode flag=%d: %v", flag, err)
		}
		if !IsBinaryPacket(raw) {
			t.Fatal("missing binary marker")
		}
		if _, err := Decode(raw); err == nil {
			t.Fatal("JSON decoder accepted binary chunk")
		}
		out, err := DecodeBinaryFileChunk(raw)
		if err != nil {
			t.Fatalf("decode flag=%d: %v", flag, err)
		}
		if out.ReplyTo != in.ReplyTo || out.Offset != in.Offset || out.Flags != in.Flags || !bytes.Equal(out.Data, in.Data) {
			t.Fatal("roundtrip mismatch")
		}
	}
	abortRaw, err := EncodeBinaryFileChunk(BinaryFileChunk{ReplyTo: "req-123", Offset: 4096, Flags: BinaryFlagAbort})
	if err != nil {
		t.Fatalf("encode abort: %v", err)
	}
	abortOut, err := DecodeBinaryFileChunk(abortRaw)
	if err != nil || abortOut.Flags != BinaryFlagAbort || len(abortOut.Data) != 0 || abortOut.Offset != 4096 {
		t.Fatalf("decode abort: %+v %v", abortOut, err)
	}
	for _, bad := range []BinaryFileChunk{
		{ReplyTo: "", Offset: 0, Flags: BinaryFlagFinal, Data: []byte("x")},
		{ReplyTo: "req", Offset: -1, Flags: BinaryFlagFinal, Data: []byte("x")},
		{ReplyTo: "req", Offset: 0, Flags: BinaryFlagFinal, Data: nil},
		{ReplyTo: "req", Offset: 0, Flags: BinaryFlagAbort, Data: []byte("x")},
		{ReplyTo: "req", Offset: 0, Flags: 0x09, Data: []byte("x")},
		{ReplyTo: "req", Offset: 0, Flags: BinaryFlagMore, Data: make([]byte, session.StreamChunkSize+1)},
	} {
		if _, err := EncodeBinaryFileChunk(bad); err == nil {
			t.Fatalf("accepted invalid chunk: %+v", bad)
		}
	}
}

func TestFileStreamNegotiationAndMatching(t *testing.T) {
	offer := HostOffer([]string{"agent.route", "session.file.read", "session.file.stream"})
	req := &session.FileStream{SessionID: "s", Ref: "ref-1", Offset: 0, Limit: 1 << 20}
	if _, ok := HostRequest(req, offer); !ok {
		t.Fatal("expected negotiated file stream")
	}
	without := HostOffer([]string{"agent.route", "session.file.read"})
	if _, ok := HostRequest(req, without); ok {
		t.Fatal("allowed unnegotiated file stream")
	}
	head := &session.FileStreamHead{SessionID: "s", Ref: "ref-1", Offset: 0, Version: "v1", Name: "app.apk", Size: 2 << 20, Length: 1 << 20}
	if _, ok := HostReply(req, head, offer); !ok {
		t.Fatal("expected valid file stream head reply")
	}
	badHead := *head
	badHead.Length = 123
	if _, ok := HostReply(req, &badHead, offer); ok {
		t.Fatal("accepted mismatched batch length")
	}
}
