package filelock

import (
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/windows"
)

func safe(f *os.File) bool {
	defer runtime.KeepAlive(f)
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 ||
		info.NumberOfLinks != 1 || info.FileSizeHigh != 0 || info.FileSizeLow != 0 {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && owner.Equals(user.User.Sid)
}

func tryFile(path string) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if !safe(f) {
		_ = f.Close()
		return nil, ErrUnsafe
	}
	err = windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if err != nil {
		_ = f.Close()
		if err == windows.ERROR_LOCK_VIOLATION {
			return nil, ErrBusy
		}
		return nil, err
	}
	return f, nil
}

// LockFileEx operates on files. Resolve the already-opened directory handle
// rather than evaluating a relative File.Name such as "." in the process cwd.
func tryDir(dir *os.File) (func(), error) {
	defer runtime.KeepAlive(dir)
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(dir.Fd()), &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return nil, err
	}
	if n == 0 || n >= uint32(len(buf)) {
		return nil, os.ErrInvalid
	}
	path := windows.UTF16ToString(buf[:n])
	held, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	valid := func() bool {
		current, e := os.Lstat(path)
		return e == nil && current.IsDir() && os.SameFile(held, current)
	}
	if !valid() {
		return nil, ErrUnsafe
	}
	f, err := Try(filepath.Join(path, ".tapit-directory.lock"))
	if err != nil {
		return nil, err
	}
	if !valid() {
		_ = f.Close()
		return nil, ErrUnsafe
	}
	return func() { RemoveAndClose(f) }, nil
}
