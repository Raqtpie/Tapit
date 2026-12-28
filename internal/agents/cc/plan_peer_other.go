//go:build !darwin

package cc

import "net"

// No verified Desktop transport identity on this platform.
func planPeerPID(net.Conn) int { return 0 }
