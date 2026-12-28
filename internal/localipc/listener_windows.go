package localipc

import (
	"os"

	"golang.org/x/sys/windows"
)

// A local AF_UNIX endpoint inherits its parent directory's private DACL.
// Refuse a shared directory instead of trying to rewrite user settings.
func PrivateDirectory(path string) error {
	if !driveLocal(path) {
		return os.ErrInvalid
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return os.ErrPermission
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !privateDACL(sd, user.User.Sid) {
		return os.ErrPermission
	}
	return nil
}

// Listen verifies the actual socket DACL with PrivateSocket after bind.
func secureSocket(string) error { return nil }
