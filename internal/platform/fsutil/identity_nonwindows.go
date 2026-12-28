//go:build !windows

package fsutil

import "os"

// IdentityAt uses the caller's existing stat result where it contains
// device, inode and link count. Some platforms require a path lookup.
func IdentityAt(_ string, info os.FileInfo) (FileIdentity, bool) { return Identity(info) }

func IdentityFile(f *os.File) (FileIdentity, bool) {
	st, err := f.Stat()
	if err != nil {
		return FileIdentity{}, false
	}
	return Identity(st)
}
