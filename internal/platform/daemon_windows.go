package platform

const autoInstallDaemon = false

// Windows will use a per-user scheduled task with profile-bound ownership.
// Never manage a machine-wide service or claim a task from its name alone.
// The foreground command and the rest of the CLI remain available.
func newServiceManager() ServiceManager {
	return foregroundOnly{reason: "Windows Task Scheduler integration is not yet available"}
}
