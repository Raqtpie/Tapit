package codex

import (
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
)

// Desktop may include a private visualization folder in addition to the
// project's workspace root. Only the server can identify its CODEX_HOME.
// A matching name under the project, another thread or any symlink is not
// sufficient. We never open the folder's contents or add it to the project.
func settingsRoots(home string, t thread, roots []string, k permissionKey) (string, bool) {
	if len(roots) == 0 || roots[0] != t.Cwd || t.Cwd == "" {
		return "", false
	}
	if len(roots) == 1 {
		return "", k.writeRoot == ""
	}
	if len(roots) != 2 || k.legacy || k.modified || k.network ||
		!filepath.IsAbs(home) || filepath.Clean(home) != home || filepath.Dir(home) == home ||
		t.CreatedAt <= 0 || nativeID(prefix+t.ID) == "" {
		return "", false
	}
	switch {
	case k.matchesProfile(workspaceProfile):
		if k.writeRoot != roots[1] {
			return "", false
		}
	case k.matchesProfile(readOnlyProfile), k.matchesProfile(fullProfile):
		if k.writeRoot != "" {
			return "", false
		}
	default:
		return "", false
	}
	d := time.Unix(t.CreatedAt, 0)
	match := func(at time.Time) bool {
		return roots[1] == filepath.Join(home, "visualizations", at.Format("2006/01/02"), t.ID)
	}
	if !match(d.UTC()) && !match(d.Local()) {
		// A restored Desktop thread can have a later createdAt. Its private
		// visualization directory still uses the day the v7 ID was issued.
		id, err := uuid.Parse(t.ID)
		if err != nil || id.Version() != 7 || id.Variant() != uuid.RFC4122 {
			return "", false
		}
		created := time.Unix(id.Time().UnixTime())
		if !match(created.UTC()) && !match(created.Local()) {
			return "", false
		}
	}
	// Canonicalize on each forced read, including just before a change.
	actual, err := filepath.EvalSymlinks(roots[1])
	if err != nil || actual != roots[1] {
		return "", false
	}
	info, err := os.Lstat(roots[1])
	if err != nil || !info.IsDir() || roots[0] == roots[1] {
		return "", false
	}
	return roots[1], true
}
