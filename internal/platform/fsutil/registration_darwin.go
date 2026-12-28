package fsutil

import "strings"

// RegistrationPath maps the system's two directory aliases at registration
// only. It never cleans traversal segments or follows arbitrary symlinks.
func RegistrationPath(path string) string {
	if strings.HasPrefix(path, "/tmp/") || strings.HasPrefix(path, "/var/") {
		return "/private" + path
	}
	return path
}
