//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !solaris && !windows

package filelock

import (
	"errors"
	"os"
)

func tryFile(string) (*os.File, error) { return nil, errors.ErrUnsupported }
func tryDir(*os.File) (func(), error)  { return nil, errors.ErrUnsupported }
func safe(*os.File) bool               { return false }
