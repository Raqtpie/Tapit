//go:build unix

package cc

import (
	"os"

	"golang.org/x/sys/unix"

	"tapit/internal/platform/fsutil"
)

func singleLink(info os.FileInfo) bool {
	st, ok := fsutil.Identity(info)
	return ok && st.SingleLink()
}

func fileID(info os.FileInfo) string {
	if st, ok := fsutil.Identity(info); ok {
		return st.ID()
	}
	return ""
}

func openSource(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}
