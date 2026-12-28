package fsutil

import "path/filepath"

// RegistrationPath normalizes path spelling only. Keep relative paths,
// traversal, UNC prefixes and all non-drive components for caller validation.
func RegistrationPath(path string) string {
	path = filepath.FromSlash(path)
	if len(path) >= 2 && path[1] == ':' && path[0] >= 'a' && path[0] <= 'z' {
		return string(path[0]-'a'+'A') + path[1:]
	}
	return path
}
