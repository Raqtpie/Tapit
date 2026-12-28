//go:build !darwin && !linux && !windows

package platform

const autoInstallDaemon = false

func newServiceManager() ServiceManager {
	return foregroundOnly{reason: "no login service backend for this operating system"}
}
