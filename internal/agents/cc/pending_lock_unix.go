//go:build darwin || linux || dragonfly || freebsd || netbsd || openbsd || solaris

package cc

import (
	"os"
	"syscall"
)

func pendingOwner(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}
