//go:build !darwin

package cc

import (
	"context"
	"errors"
	"os/exec"
)

func pluginCommand(context.Context, string, string, []string, string, string, map[string]string) (*exec.Cmd, error) {
	return nil, errors.ErrUnsupported
}
