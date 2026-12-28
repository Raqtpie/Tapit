//go:build tapit_p2p

package p2p

import (
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/pion/datachannel"
	"github.com/pion/webrtc/v4"
)

const chunk = 8192

// Adapt ordered, reliable SCTP messages to the byte stream required by TLS.
type stream struct {
	ch              datachannel.ReadWriteCloserDeadliner
	pc              *webrtc.PeerConnection
	stop            func() bool
	once            sync.Once
	closeErr        error
	readMu, writeMu sync.Mutex
	buf             [chunk]byte
	pending         []byte
}

func (s *stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	if len(s.pending) == 0 {
		n, text, err := s.ch.ReadDataChannel(s.buf[:])
		if err != nil {
			return 0, err
		}
		if text || n == 0 {
			return 0, errors.New("expected binary peer frame")
		}
		s.pending = s.buf[:n]
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}
func (s *stream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	total := 0
	for len(p) > 0 {
		size := min(len(p), chunk)
		n, err := s.ch.WriteDataChannel(p[:size], false)
		total += n
		if err != nil {
			return total, err
		}
		if n != size {
			return total, io.ErrShortWrite
		}
		p = p[size:]
	}
	return total, nil
}
func (s *stream) Close() error {
	s.once.Do(func() { s.stop(); s.closeErr = errors.Join(s.ch.Close(), s.pc.Close()) })
	return s.closeErr
}

type endpoint string

func (endpoint) Network() string                     { return "webrtc" }
func (e endpoint) String() string                    { return string(e) }
func (s *stream) LocalAddr() net.Addr                { return endpoint("local") }
func (s *stream) RemoteAddr() net.Addr               { return endpoint("paired") }
func (s *stream) SetReadDeadline(t time.Time) error  { return s.ch.SetReadDeadline(t) }
func (s *stream) SetWriteDeadline(t time.Time) error { return s.ch.SetWriteDeadline(t) }
func (s *stream) SetDeadline(t time.Time) error {
	return errors.Join(s.SetReadDeadline(t), s.SetWriteDeadline(t))
}
