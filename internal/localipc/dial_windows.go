package localipc

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Recent Windows supports AF_UNIX. UNC paths are not local IPC.
func driveLocal(address string) bool {
	volume := filepath.VolumeName(address)
	return len(volume) == 2 && volume[1] == ':' && filepath.IsAbs(address)
}
func dial(ctx context.Context, address string) (net.Conn, error) {
	if !driveLocal(address) {
		return nil, os.ErrInvalid
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", address)
}

// Inspect the socket and its DACL through the same handle. Windows files
// report synthetic Unix permissions, so the mode alone is insufficient.
func PrivateSocket(address string) (os.FileInfo, error) {
	if !driveLocal(address) {
		return nil, os.ErrInvalid
	}
	path, err := windows.UTF16PtrFromString(address)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(path, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), address)
	if f == nil {
		_ = windows.CloseHandle(h)
		return nil, os.ErrInvalid
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode()&os.ModeSocket == 0 {
		return nil, os.ErrPermission
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	if !privateDACL(sd, user.User.Sid) {
		return nil, os.ErrPermission
	}
	return st, nil
}

func privateDACL(sd *windows.SECURITY_DESCRIPTOR, sid *windows.SID) bool {
	if sd == nil || !sd.IsValid() || sid == nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(sid) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	granted := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var entry *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &entry) != nil || entry == nil {
			return false
		}
		if entry.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || entry.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if entry.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		trustee := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
		if !trustee.IsValid() || !trustee.Equals(sid) {
			return false
		}
		granted = granted || entry.Mask != 0
	}
	return granted
}
