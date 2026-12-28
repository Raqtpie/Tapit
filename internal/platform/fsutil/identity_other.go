//go:build !unix && !windows

package fsutil

import "os"

// No stable handle identity yet. Keep overwrite approvals unavailable
// until the platform supplies an equivalent handle-based snapshot.
func Identity(os.FileInfo) (FileIdentity, bool) {
	return FileIdentity{}, false
}
