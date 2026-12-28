package fsutil

import (
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows FileInfo.Sys only exposes Win32FileAttributeData. It lacks the
// volume, file index and link count. Never reopen just info.Name(), which
// is a basename and could refer to a different object under the caller's cwd.
func Identity(os.FileInfo) (FileIdentity, bool) { return FileIdentity{}, false }

// IdentityAt opens metadata only. OPEN_REPARSE_POINT keeps the final link
// visible and BACKUP_SEMANTICS allows directory handles without enumeration.
func IdentityAt(path string, info os.FileInfo) (FileIdentity, bool) {
	if info == nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return FileIdentity{}, false
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return FileIdentity{}, false
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return FileIdentity{}, false
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		_ = windows.CloseHandle(h)
		return FileIdentity{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !os.SameFile(info, st) || st.Mode() != info.Mode() ||
		st.Size() != info.Size() || !st.ModTime().Equal(info.ModTime()) {
		return FileIdentity{}, false
	}
	return IdentityFile(f)
}

// FILE_BASIC_INFO carries the NTFS metadata change time. CreationTime
// does not change on later renames or metadata edits.
type fileBasicInfo struct {
	Created, Accessed, Written, Changed windows.Filetime
	Attributes                          uint32
	_                                   uint32
}

func IdentityFile(f *os.File) (FileIdentity, bool) {
	if f == nil {
		return FileIdentity{}, false
	}
	rc, err := f.SyscallConn()
	if err != nil {
		return FileIdentity{}, false
	}
	var attrs windows.ByHandleFileInformation
	var times fileBasicInfo
	var ok bool
	err = rc.Control(func(fd uintptr) {
		h := windows.Handle(fd)
		ok = windows.GetFileInformationByHandle(h, &attrs) == nil &&
			attrs.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && attrs.NumberOfLinks > 0 &&
			windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&times)), uint32(unsafe.Sizeof(times))) == nil &&
			times.Attributes == attrs.FileAttributes && times.Written == attrs.LastWriteTime
	})
	index := uint64(attrs.FileIndexHigh)<<32 | uint64(attrs.FileIndexLow)
	if err != nil || !ok || index == 0 {
		return FileIdentity{}, false
	}
	mt, ct := time.Unix(0, times.Written.Nanoseconds()), time.Unix(0, times.Changed.Nanoseconds())
	return FileIdentity{
		Device: uint64(attrs.VolumeSerialNumber), Inode: index, Mode: uint64(attrs.FileAttributes), Links: uint64(attrs.NumberOfLinks),
		Size:     int64(attrs.FileSizeHigh)<<32 | int64(attrs.FileSizeLow),
		MTimeSec: mt.Unix(), MTimeNS: int64(mt.Nanosecond()), CTimeSec: ct.Unix(), CTimeNS: int64(ct.Nanosecond()),
	}, true
}
