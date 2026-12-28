//go:build !unix && !windows

package localipc

import "errors"

func PrivateDirectory(string) error { return errors.ErrUnsupported }
func secureSocket(string) error     { return errors.ErrUnsupported }
