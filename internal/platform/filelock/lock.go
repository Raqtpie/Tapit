// Package filelock provides non-blocking, kernel-owned inter-process locks.
// Closing a descriptor also releases its lock if a process exits unexpectedly.
package filelock

import (
	"errors"
	"os"
	"sync"
	"time"
)

var (
	ErrBusy   = errors.New("file already locked")
	ErrUnsafe = errors.New("expected a private empty lock file owned by the current user")
)

// Try acquires an exclusive lock on an empty, single-link file. A caller
// needing persistent lock names may simply Close the returned descriptor.
func Try(path string) (*os.File, error) {
	if s, err := os.Lstat(path); err == nil {
		if !s.Mode().IsRegular() || s.Size() != 0 {
			return nil, ErrUnsafe
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	f, err := tryFile(path)
	if err != nil {
		return nil, err
	}
	// A contender may have opened the file just before its former owner
	// removed it. Only proceed if the locked object is still at this name.
	if !same(f) {
		_ = f.Close()
		return nil, ErrUnsafe
	}
	return f, nil
}

func same(f *os.File) bool {
	if !safe(f) {
		return false
	}
	s, err := f.Stat()
	if err != nil || !s.Mode().IsRegular() || s.Size() != 0 {
		return false
	}
	now, err := os.Lstat(f.Name())
	return err == nil && now.Mode().IsRegular() && os.SameFile(s, now)
}

// RemoveAndClose retires a transient name while still holding the lock.
// Replaced and modified files are left untouched.
func RemoveAndClose(f *os.File) {
	if same(f) {
		_ = os.Remove(f.Name())
	}
	_ = f.Close()
}

// LockDir locks an already opened directory. Call release before closing dir.
// A non-positive wait tries once. A positive wait bounds contention retries.
func LockDir(dir *os.File, wait time.Duration) (release func(), err error) {
	s, err := dir.Stat()
	if err != nil {
		return nil, err
	}
	if !s.IsDir() {
		return nil, os.ErrInvalid
	}
	end := time.Now().Add(wait)
	for {
		release, err = tryDir(dir)
		if err == nil {
			return sync.OnceFunc(release), nil
		}
		left := time.Until(end)
		if !errors.Is(err, ErrBusy) || left <= 0 {
			return nil, err
		}
		time.Sleep(min(5*time.Millisecond, left))
	}
}
