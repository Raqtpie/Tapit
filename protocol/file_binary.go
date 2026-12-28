package protocol

import (
	"encoding/binary"

	"tapit/protocol/session"
)

const (
	// BinaryFileChunkTag distinguishes raw binary file packets from JSON frames
	// (which always start with '{'). Only emitted after session.file.stream negotiation.
	BinaryFileChunkTag byte = 0x01
	// BinaryKeepaliveTag is a 1-byte one-way keepalive from an authenticated phone
	// to refresh NAT, reverse-proxy and relay idle deadlines without a reply frame.
	BinaryKeepaliveTag byte = 0x02
	BinaryFlagFinal    byte = 0x00
	BinaryFlagMore     byte = 0x01
	BinaryFlagAbort    byte = 0x02
	binaryHeaderLen         = 12 // tag(1) + flags(1) + replyToLen(2) + offset(8)
)

type BinaryFileChunk struct {
	ReplyTo string
	Offset  int64
	Flags   byte
	Data    []byte
}

func IsBinaryPacket(raw []byte) bool {
	return len(raw) > 0 && raw[0] == BinaryFileChunkTag
}

func EncodeBinaryFileChunk(c BinaryFileChunk) ([]byte, error) {
	if !label(c.ReplyTo, 128) || c.Offset < 0 || c.Offset >= 1<<53 {
		return nil, ErrInvalid
	}
	switch c.Flags {
	case BinaryFlagFinal, BinaryFlagMore:
		if len(c.Data) == 0 || len(c.Data) > session.StreamChunkSize {
			return nil, ErrInvalid
		}
	case BinaryFlagAbort:
		if len(c.Data) != 0 {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	total := binaryHeaderLen + len(c.ReplyTo) + len(c.Data)
	if total > MaxBytes {
		return nil, ErrInvalid
	}
	out := make([]byte, total)
	out[0] = BinaryFileChunkTag
	out[1] = c.Flags
	binary.BigEndian.PutUint16(out[2:4], uint16(len(c.ReplyTo)))
	binary.BigEndian.PutUint64(out[4:12], uint64(c.Offset))
	copy(out[12:], c.ReplyTo)
	copy(out[12+len(c.ReplyTo):], c.Data)
	return out, nil
}

func DecodeBinaryFileChunk(raw []byte) (BinaryFileChunk, error) {
	if len(raw) < binaryHeaderLen || len(raw) > MaxBytes || raw[0] != BinaryFileChunkTag {
		return BinaryFileChunk{}, ErrInvalid
	}
	flags := raw[1]
	idLen := int(binary.BigEndian.Uint16(raw[2:4]))
	offset := binary.BigEndian.Uint64(raw[4:12])
	if idLen == 0 || idLen > 128 || binaryHeaderLen+idLen > len(raw) || offset >= 1<<53 {
		return BinaryFileChunk{}, ErrInvalid
	}
	replyTo := string(raw[12 : 12+idLen])
	if !label(replyTo, 128) {
		return BinaryFileChunk{}, ErrInvalid
	}
	data := raw[12+idLen:]
	switch flags {
	case BinaryFlagFinal, BinaryFlagMore:
		if len(data) == 0 || len(data) > session.StreamChunkSize {
			return BinaryFileChunk{}, ErrInvalid
		}
	case BinaryFlagAbort:
		if len(data) != 0 {
			return BinaryFileChunk{}, ErrInvalid
		}
	default:
		return BinaryFileChunk{}, ErrInvalid
	}
	return BinaryFileChunk{ReplyTo: replyTo, Offset: int64(offset), Flags: flags, Data: data}, nil
}
