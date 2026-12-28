package cc

import (
	"net"

	"golang.org/x/sys/unix"
)

// The Mod uses an in-process Unix client. Ask the socket for its peer PID
// only; do not inspect any process image, arguments or environment.
func planPeerPID(conn net.Conn) int {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return 0
	}
	var pid int
	if err = raw.Control(func(fd uintptr) {
		p, e := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
		if e == nil && p > 1 {
			pid = p
		}
	}); err != nil {
		return 0
	}
	return pid
}
