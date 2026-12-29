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

func ScheduleHandoff(string, string, bool) (string, error) { return "", errDock }
func HandoffStatus(string, string) string                  { return "" }
func RunHandoff(context.Context, string) error             { return errDock }
func lockDispatch(string) (func(), error)                  { return nil, errDock }
