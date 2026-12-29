//go:build unix

package codex

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"tapit/internal/platform/fsutil"
)

func privateScreenshot(path string) bool {
	dir := filepath.Dir(path)
	root := filepath.Dir(dir)
	if root != fsutil.RegistrationPath(filepath.Clean(os.TempDir())) && root != filepath.Clean(fsutil.RegistrationPath("/tmp/")) {
		return false
	}
	if strings.HasPrefix(filepath.Base(dir), ".") || strings.HasPrefix(filepath.Base(path), ".") {
		return false
	}
	for _, name := range []string{dir, path} {
		st, err := os.Lstat(name)
		if err != nil || (name == dir && (!st.IsDir() || st.Mode().Perm()&0077 != 0)) || (name == path && !st.Mode().IsRegular()) {
			return false
		}
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != uint32(os.Getuid()) {
			return false
		}
	}
	return true
}
