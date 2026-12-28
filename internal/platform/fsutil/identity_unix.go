//go:build unix

package fsutil

import (
	"os"
	"syscall"
)

// Identity snapshots the metadata already returned by the kernel.
func Identity(info os.FileInfo) (FileIdentity, bool) {
	if info == nil {
		return FileIdentity{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return FileIdentity{}, false
	}
	mt, ct := statTimes(st)
	return FileIdentity{
		Device: uint64(st.Dev), Inode: uint64(st.Ino), Mode: uint64(st.Mode), Links: uint64(st.Nlink),
		Size: st.Size, MTimeSec: int64(mt.Sec), MTimeNS: int64(mt.Nsec), CTimeSec: int64(ct.Sec), CTimeNS: int64(ct.Nsec),
	}, true
}
