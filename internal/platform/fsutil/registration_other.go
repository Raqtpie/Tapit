//go:build !darwin && !windows

package fsutil

func RegistrationPath(path string) string { return path }
