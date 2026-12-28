// Package fsutil provides filesystem identity snapshots for local agents.
package fsutil

import "fmt"

// FileIdentity identifies the underlying file and its revision. Access
// time, allocation hints and padding are intentionally excluded.
type FileIdentity struct {
	Device, Inode, Mode, Links                 uint64
	Size, MTimeSec, MTimeNS, CTimeSec, CTimeNS int64
}

// ID identifies the object across content changes. Keep the existing
// decimal device:inode representation used by registration records.
func (id FileIdentity) ID() string {
	return fmt.Sprintf("%d:%d", id.Device, id.Inode)
}

func (id FileIdentity) SingleLink() bool { return id.Links == 1 }
