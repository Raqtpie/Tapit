//go:build !unix && !windows

package localipc

import (
	"context"
	"errors"
	"net"
	"os"
)

func dial(context.Context, string) (net.Conn, error) { return nil, errors.ErrUnsupported }
func PrivateSocket(string) (os.FileInfo, error)      { return nil, errors.ErrUnsupported }
