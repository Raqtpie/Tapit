//go:build !darwin && !linux && !dragonfly && !freebsd && !netbsd && !openbsd && !solaris

package cc

import "os"

func pendingOwner(os.FileInfo) bool { return false }
