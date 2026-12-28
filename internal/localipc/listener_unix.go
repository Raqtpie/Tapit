//go:build unix

package localipc

import (
	"os"
	"syscall"
)

// PrivateDirectory checks the parent before a service inspects, retires
// or creates a local endpoint. Never follow a symlink in the last component.
func PrivateDirectory(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	raw, ok := st.Sys().(*syscall.Stat_t)
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 || !ok || int(raw.Uid) != os.Geteuid() {
		return os.ErrPermission
	}
	return nil
}

func secureSocket(address string) error { return os.Chmod(address, 0600) }
