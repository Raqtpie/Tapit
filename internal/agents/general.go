package agents

import (
	"errors"
	"os"
	"path/filepath"
)

// ValidateGeneralDir checks a previously resolved local directory. An explicit
// general workspace must be separate from Tapit's state and must not encompass
// the user's entire home. The caller still controls project selection.
func ValidateGeneralDir(path, tapitHome string) error {
	invalid := errors.New("choose an existing dedicated directory for --general-dir outside the Tapit data directory")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) == path || tapitHome == "" {
		return invalid
	}
	root, err := filepath.EvalSymlinks(tapitHome)
	if err != nil {
		return invalid
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return invalid
	}
	user, err := filepath.EvalSymlinks(home)
	if err != nil {
		return invalid
	}
	under := func(parent, child string) bool {
		// Directory identity also catches alternate case and Unicode spellings
		// on filesystems that do not distinguish them.
		base, e := os.Stat(parent)
		if e != nil || !base.IsDir() {
			return true
		}
		for {
			f, e := os.Stat(child)
			if e != nil || !f.IsDir() || os.SameFile(base, f) {
				return true
			}
			up := filepath.Dir(child)
			if up == child {
				return false
			}
			child = up
		}
	}
	if under(path, user) || under(path, root) || under(root, path) {
		return invalid
	}
	return nil
}
