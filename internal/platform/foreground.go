//go:build !darwin && !linux

package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
)

type foregroundOnly struct{ reason string }

func (m foregroundOnly) unavailable() error {
	return fmt.Errorf("%s; use tapit daemon in the foreground: %w", m.reason, errors.ErrUnsupported)
}
func (m foregroundOnly) Install(context.Context, string, string) (bool, error) {
	return false, m.unavailable()
}
func (m foregroundOnly) Uninstall(context.Context, string) error       { return m.unavailable() }
func (m foregroundOnly) Restart(context.Context, string, string) error { return m.unavailable() }
func (m foregroundOnly) Status(context.Context, string) (string, error) {
	return ServiceUnsupported, m.unavailable()
}
func (m foregroundOnly) Logs(context.Context, string, io.Writer) error { return m.unavailable() }
