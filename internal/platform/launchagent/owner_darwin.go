package launchagent

import (
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func (j Job) Owns(path string) bool {
	fd, err := unix.Open(path, unix.O_NOFOLLOW|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode != unix.S_IFREG|0600 || int(st.Uid) != os.Geteuid() || st.Nlink != 1 || st.Size > maxManifest {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxManifest+1))
	return err == nil && j.matches(raw)
}
