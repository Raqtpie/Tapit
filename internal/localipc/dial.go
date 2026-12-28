// Package localipc owns the transport boundary for local, stream-oriented
// IPC. Peers keep their own protocol and authentication requirements.
package localipc

import (
	"context"
	"net"
)

// DialContext connects only to the specified local endpoint. A caller
// retains its timeout, cancellation, error inspection and peer checks.
// Never reinterpret a path as a TCP endpoint or consult proxy settings.
func DialContext(ctx context.Context, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return dial(ctx, address)
}
