package security

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

var ErrIdentity = errors.New("Tapit device authentication failed")

// ControlALPN negotiates the application wire format only after pairing.
// A control connection must agree on this protocol before any request is read.
const ControlALPN = "tapit/1"

func AcceptControl(ctx context.Context, raw net.Conn, host tls.Certificate, expected string) (*tls.Conn, error) {
	conn, err := accept(ctx, raw, host, expected, false, []string{ControlALPN})
	if err == nil && conn.ConnectionState().NegotiatedProtocol != ControlALPN {
		raw.Close()
		return nil, ErrIdentity
	}
	return conn, err
}

// Accept requires a TLS CertificateVerify signature even during enrollment.
// Only the one-time enrollment path may use an unpinned, newly generated peer key.
func Accept(ctx context.Context, raw net.Conn, host tls.Certificate, expected string, enrolling bool) (*tls.Conn, error) {
	return accept(ctx, raw, host, expected, enrolling, nil)
}

func accept(ctx context.Context, raw net.Conn, host tls.Certificate, expected string, enrolling bool, protocols []string) (*tls.Conn, error) {
	if enrolling != (expected == "") {
		return nil, ErrIdentity
	}
	cfg := &tls.Config{NextProtos: protocols, MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{host},
		ClientAuth: tls.RequireAnyClientCert, SessionTicketsDisabled: true,
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) == 0 || s.DidResume {
				return ErrIdentity
			}
			cert := s.PeerCertificates[0]
			pub, ok := cert.PublicKey.(*ecdsa.PublicKey)
			now := time.Now()
			if !ok || pub.Curve != elliptic.P256() || now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
				return ErrIdentity
			}
			if !enrolling && Pin(cert) != expected {
				return ErrIdentity
			}
			return nil
		}}
	c := tls.Server(raw, cfg)
	timeout, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := c.HandshakeContext(timeout); err != nil {
		return nil, err
	}
	return c, nil
}

// A 4-byte network-order length separates protocol frames on the TLS stream.
const MaxPacket = 256 << 10

func Read(r io.Reader) ([]byte, error) {
	var n uint32
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return nil, err
	}
	if n == 0 || n > MaxPacket {
		return nil, errors.New("invalid Tapit packet length")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}
func Write(w io.Writer, b []byte) error {
	if len(b) == 0 || len(b) > MaxPacket {
		return errors.New("invalid Tapit packet length")
	}
	p := make([]byte, 4+len(b))
	binary.BigEndian.PutUint32(p, uint32(len(b)))
	copy(p[4:], b)
	n, err := w.Write(p)
	if err == nil && n != len(p) {
		return io.ErrShortWrite
	}
	return err
}
