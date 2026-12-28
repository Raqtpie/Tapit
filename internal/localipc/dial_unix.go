//go:build unix

package localipc

import (
	"context"
	"net"
	"os"
)

// Keep the underlying *net.OpError (including ECONNREFUSED) so a service
// can distinguish a stale Unix socket from an unreadable live endpoint.
func dial(ctx context.Context, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", address)
}

// PrivateSocket returns the endpoint identity used for connection
// continuity checks. Check before dialing and again after the handshake.
func PrivateSocket(address string) (os.FileInfo, error) {
	st, err := os.Stat(address)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSocket == 0 || st.Mode().Perm()&0077 != 0 {
		return nil, os.ErrPermission
	}
	return st, nil
}
