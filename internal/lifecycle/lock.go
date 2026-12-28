package lifecycle

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"tapit/internal/platform/filelock"
)

// A kernel-held lock is released on exit, even if its file survives a crash.
func Lock(dir string) (func(), error) {
	path := filepath.Join(dir, ".tapit-maintenance")
	f, err := filelock.Try(path)
	if errors.Is(err, filelock.ErrUnsafe) {
		return nil, ErrForeign
	}
	if err != nil {
		return nil, fmt.Errorf("cannot acquire Tapit maintenance lock at %q: %w", path, err)
	}
	return sync.OnceFunc(func() { filelock.RemoveAndClose(f) }), nil
}
