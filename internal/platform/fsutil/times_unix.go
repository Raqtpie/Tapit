//go:build unix && !darwin && !freebsd && !netbsd

package fsutil

import "syscall"

func statTimes(st *syscall.Stat_t) (syscall.Timespec, syscall.Timespec) {
	return st.Mtim, st.Ctim
}
