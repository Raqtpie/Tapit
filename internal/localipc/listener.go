package localipc

import (
	"net"
	"os"
	"path/filepath"
	"sync"
)

// Listen creates one private local stream. Existing endpoints are never
// removed here; the service must independently establish that its own
// previous endpoint is stale. There is no TCP fallback.
func Listen(address string) (net.Listener, error) {
	if !filepath.IsAbs(address) || address != filepath.Clean(address) {
		return nil, os.ErrInvalid
	}
	if err := PrivateDirectory(filepath.Dir(address)); err != nil {
		return nil, err
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: address})
	if err != nil {
		return nil, err
	}
	// A renamed endpoint may be replaced by a different listener before
	// shutdown. Never unlink the replacement on the old listener's Close.
	l.SetUnlinkOnClose(false)
	st, err := os.Lstat(address)
	if err != nil || st.Mode()&os.ModeSocket == 0 {
		_ = l.Close()
		if err != nil {
			return nil, err
		}
		return nil, os.ErrPermission
	}
	listener := &privateListener{Listener: l, address: address, endpoint: st}
	if err = secureSocket(address); err != nil {
		_ = listener.Close()
		return nil, err
	}
	now, err := PrivateSocket(address)
	if err != nil || !os.SameFile(st, now) {
		_ = listener.Close()
		return nil, os.ErrPermission
	}
	return listener, nil
}

type privateListener struct {
	net.Listener
	address  string
	endpoint os.FileInfo
	once     sync.Once
}

func (l *privateListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() {
		if st, e := os.Lstat(l.address); e == nil && st.Mode()&os.ModeSocket != 0 && os.SameFile(l.endpoint, st) {
			_ = os.Remove(l.address)
		}
	})
	return err
}
