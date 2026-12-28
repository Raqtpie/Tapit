package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"tapit/internal/security"
	"tapit/protocol"
	"tapit/protocol/session"
)

var (
	errFileUnavailable = errors.New("file_unavailable")
	errStorage         = errors.New("storage")
)

type downloadRequest struct {
	Agent     string
	SessionID string
	Ref       string
	Name      string
	Dest      string
	Offset    int64
	Version   string
	Limit     int64
	MaxBytes  int64
}

type downloadResult struct {
	Version string `json:"version"`
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Offset  int64  `json:"offset"`
	Done    bool   `json:"done"`
}

func (l *link) downloadBatch(req downloadRequest) (downloadResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var empty downloadResult
	if l.broken {
		return empty, errLink
	}
	if req.Dest == "" || !filepath.IsAbs(req.Dest) || req.Name == "" {
		return empty, errFileUnavailable
	}
	limit := req.Limit
	if limit <= 0 || limit > session.StreamBatchSize {
		limit = 1 << 20
	}
	q := session.FileStream{
		SessionID: req.SessionID,
		Ref:       req.Ref,
		Offset:    req.Offset,
		Version:   req.Version,
		Limit:     limit,
	}
	frame := protocol.Frame{ID: uuid.NewString(), Agent: req.Agent, Body: &q}
	data, err := frame.Encode()
	if err != nil {
		return empty, errFileUnavailable
	}
	offer := l.wire.offer(frame)
	if _, ok := protocol.HostRequest(frame.Body, offer); !ok {
		return empty, errNotNegotiated
	}
	if l.conn.SetDeadline(time.Now().Add(40*time.Second)) != nil {
		l.fail()
		return empty, errLink
	}
	prior := l.follow
	l.follow = nil
	if prior != nil && prior.id == frame.ID {
		l.fail()
		return empty, errFrame
	}
	if err := security.Write(l.conn, data); err != nil {
		l.fail()
		return empty, errLink
	}
	var head *session.FileStreamHead
	for {
		raw, err := security.Read(l.conn)
		if err != nil {
			l.fail()
			return empty, errLink
		}
		r, err := protocol.Decode(raw)
		if err != nil {
			l.fail()
			return empty, errFrame
		}
		if prior != nil && r.ReplyTo == prior.id {
			if _, prior, err = prior.consume(r); err != nil {
				l.fail()
				return empty, err
			}
			continue
		}
		reply, err := l.wire.reply(&q, offer, frame.ID, r)
		if err != nil {
			l.fail()
			return empty, err
		}
		if _, isRes := reply.Body.(*session.Result); isRes {
			return empty, errFileUnavailable
		}
		h, ok := reply.Body.(*session.FileStreamHead)
		if !ok || h.Name != req.Name {
			l.fail()
			return empty, errFrame
		}
		head = h
		break
	}

	drainRemaining := func(expectedOff, end int64) error {
		for expectedOff < end {
			if l.conn.SetDeadline(time.Now().Add(35*time.Second)) != nil {
				l.fail()
				return errLink
			}
			raw, err := security.Read(l.conn)
			if err != nil {
				l.fail()
				return errLink
			}
			chunk, err := protocol.DecodeBinaryFileChunk(raw)
			if err != nil || chunk.ReplyTo != frame.ID {
				l.fail()
				return errFrame
			}
			if chunk.Flags == protocol.BinaryFlagAbort {
				return nil
			}
			expectedOff += int64(len(chunk.Data))
			if chunk.Flags == protocol.BinaryFlagFinal {
				return nil
			}
		}
		return nil
	}

	if req.MaxBytes > 0 && head.Size > req.MaxBytes {
		if head.Length > 0 {
			if err := drainRemaining(head.Offset, head.Offset+head.Length); err != nil {
				return empty, err
			}
		}
		return empty, errStorage
	}

	var f *os.File
	var openErr error
	if req.Offset == 0 {
		f, openErr = os.OpenFile(req.Dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	} else {
		f, openErr = os.OpenFile(req.Dest, os.O_WRONLY, 0600)
		if openErr == nil {
			st, statErr := f.Stat()
			if statErr != nil || st.Size() != req.Offset {
				_ = f.Close()
				f, openErr = nil, errStorage
			} else if _, seekErr := f.Seek(req.Offset, io.SeekStart); seekErr != nil {
				_ = f.Close()
				f, openErr = nil, errStorage
			}
		}
	}
	if openErr != nil {
		if head.Length > 0 {
			if err := drainRemaining(head.Offset, head.Offset+head.Length); err != nil {
				return empty, err
			}
		}
		return empty, errStorage
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()

	if head.Length == 0 {
		if err := f.Close(); err != nil {
			f = nil
			return empty, errStorage
		}
		f = nil
		return downloadResult{
			Version: head.Version,
			Name:    head.Name,
			Size:    head.Size,
			Offset:  head.Offset,
			Done:    head.Offset == head.Size,
		}, nil
	}

	expectedOff := head.Offset
	end := head.Offset + head.Length
	var writeErr error
	for {
		if l.conn.SetDeadline(time.Now().Add(35*time.Second)) != nil {
			l.fail()
			return empty, errLink
		}
		raw, err := security.Read(l.conn)
		if err != nil {
			l.fail()
			return empty, errLink
		}
		chunk, err := protocol.DecodeBinaryFileChunk(raw)
		if err != nil || chunk.ReplyTo != frame.ID {
			l.fail()
			return empty, errFrame
		}
		if chunk.Flags == protocol.BinaryFlagAbort {
			return empty, errFileUnavailable
		}
		if chunk.Offset != expectedOff || expectedOff+int64(len(chunk.Data)) > end {
			l.fail()
			return empty, errFrame
		}
		if writeErr == nil {
			if n, err := f.Write(chunk.Data); err != nil || n != len(chunk.Data) {
				writeErr = errStorage
			}
		}
		expectedOff += int64(len(chunk.Data))
		if chunk.Flags == protocol.BinaryFlagFinal {
			if expectedOff != end {
				l.fail()
				return empty, errFrame
			}
			break
		}
		if expectedOff >= end {
			l.fail()
			return empty, errFrame
		}
	}
	if err := f.Close(); err != nil && writeErr == nil {
		writeErr = errStorage
	}
	f = nil
	if writeErr != nil {
		return empty, writeErr
	}
	return downloadResult{
		Version: head.Version,
		Name:    head.Name,
		Size:    head.Size,
		Offset:  expectedOff,
		Done:    expectedOff == head.Size,
	}, nil
}
