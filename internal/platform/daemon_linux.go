package platform

import (
	"context"
	"io"

	"tapit/internal/daemon"
)

const autoInstallDaemon = false

func newServiceManager() ServiceManager {
	return systemdManager{
		control: func(ctx context.Context, w io.Writer, args ...string) error {
			return serviceCommand(ctx, w, "/usr/bin/systemctl", append([]string{"--user", "--no-pager"}, args...)...)
		},
		journal: func(ctx context.Context, w io.Writer, args ...string) error {
			return serviceCommand(ctx, w, "/usr/bin/journalctl", append([]string{"--user", "--no-pager", "--lines=200"}, args...)...)
		},
		reachable: daemon.Reachable,
	}
}
