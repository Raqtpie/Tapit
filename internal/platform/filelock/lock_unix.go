//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package filelock

import (
	"os"
	"runtime"

	"golang.org/x/sys/unix"
)

func safe(f *os.File) bool {
	defer runtime.KeepAlive(f)
	var st unix.Stat_t
	return unix.Fstat(int(f.Fd()), &st) == nil && st.Mode == unix.S_IFREG|0600 &&
		st.Nlink == 1 && int(st.Uid) == os.Geteuid() && st.Size == 0
}

func lock(f *os.File) error {
	defer runtime.KeepAlive(f)
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if err == unix.EWOULDBLOCK {
		return ErrBusy
	}
	return err
}

func tryFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	if !safe(f) {
		_ = f.Close()
		return nil, ErrUnsafe
	}
	if err := lock(f); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// Keep using the directory inode so older CC hooks and new ones serialize.
func tryDir(dir *os.File) (func(), error) {
	if err := lock(dir); err != nil {
		return nil, err
	}
	return func() {
		_ = unix.Flock(int(dir.Fd()), unix.LOCK_UN)
		runtime.KeepAlive(dir)
	}, nil
}
