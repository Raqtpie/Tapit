package platform

import (
	"context"
	"errors"
	"io"
)

// ServiceManager controls the login service for exactly one Tapit profile.
// Install returns true only if it created the service, so that callers can
// roll back a failed connection without removing an existing installation.
type ServiceManager interface {
	Install(ctx context.Context, home, listen string) (created bool, err error)
	Uninstall(ctx context.Context, home string) error
	Status(ctx context.Context, home string) (string, error)
	Restart(ctx context.Context, home, listen string) error
	Logs(ctx context.Context, home string, out io.Writer) error
}

const (
	daemonLabel             = "dev.tapit.daemon"
	ServiceLoaded           = "loaded"
	ServiceUnloaded         = "unloaded"
	ServiceNotInstalled     = "not-installed"
	ServiceDifferentProfile = "different-profile"
	ServiceUnsupported      = "unsupported"
)

var errForeign = errors.New("another Tapit profile or an unrecognized login item owns this daemon; left it unchanged")

// NewServiceManager selects the platform's per-user service backend.
// Creating a manager never contacts the operating system's service manager.
func NewServiceManager() ServiceManager { return newServiceManager() }

// AutoInstallDaemon keeps the existing implicit login-item behavior confined
// to platforms that opt into it. Other backends require explicit installation.
func AutoInstallDaemon() bool { return autoInstallDaemon }

// DaemonStatus reports a display value even on systems without login services.
func DaemonStatus(ctx context.Context, home string) string {
	status, err := NewServiceManager().Status(ctx, home)
	if err != nil && status == "" {
		return "unavailable"
	}
	return status
}
