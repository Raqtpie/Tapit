//go:build !darwin || !cgo

package codex

import (
	"context"
	"errors"
)

var errDock = errors.New("managed Dock support requires the macOS build with cgo; use --socket for an existing shared service")

func installDock(context.Context, *Adapter, settings) error { return errDock }
func resumeDock(context.Context, *Adapter, settings) error  { return errDock }
func removeDock(context.Context, *Adapter, settings) error  { return errDock }
func RunDock(context.Context, string) error                 { return errDock }
func DockStatus(string) string                              { return "" }
func managedWorker(context.Context, string, settings, bool) (string, string, error) {
	return "", "", errDock
}

func StageWorker(string, string, bool) (string, error)    { return "", errDock }
func HandoffStatus(string, string) string                 { return "" }
func RestartWorker(context.Context, string, string) error { return errDock }
func lockDispatch(string) (func(), error)                 { return nil, errDock }

func openManaged(context.Context, string, settings) (*client, error) { return nil, errDock }
