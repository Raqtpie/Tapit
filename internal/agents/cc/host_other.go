//go:build !darwin

package cc

import (
	"context"
	"errors"
)

var errDesktopUnsupported = errors.New("Claude Desktop integration currently supports macOS")

func checkDesktopHost() error                      { return errDesktopUnsupported }
func hostProjectPath(path string) string           { return path }
func hostInstallPath(path string) string           { return path }
func desktopInstance(context.Context) string       { return "" }
func openDesktopURL(context.Context, string) error { return errDesktopUnsupported }
