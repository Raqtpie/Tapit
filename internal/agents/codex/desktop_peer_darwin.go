//go:build darwin && cgo

package codex

import "path/filepath"

const (
	bundledCLI = bundle + "/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"
	spotHelper = bundle + "/Resources/Spot.app/Contents/MacOS/ChatGPT Dot"
	uiHelper   = bundle + "/Frameworks/Codex Framework.framework/Versions/*/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
)

// Desktop and its Spot helper can each spawn a bundled codex process.
// Names and locations alone cannot establish which server is in use.
type desktopRoles struct {
	main, spot, unknown bool
	spotPID             int
	ui                  []int
}

// walkDesktop reports parents before their children.
func (r *desktopRoles) observe(root, parent, child int, codex bool, executable func(int) string) {
	if !codex {
		if parent == root {
			path := executable(child)
			if path == spotHelper || path == bundle+"/Resources/Spot.app/Contents/MacOS/Spot" {
				r.spotPID = child
			}
			if ok, _ := filepath.Match(uiHelper, path); ok {
				r.ui = append(r.ui, child)
			}
		}
		return
	}
	if executable(child) != bundledCLI {
		r.unknown = true
		return
	}
	switch {
	case parent == root && !r.main:
		r.main = true
	case r.spotPID > 1 && parent == r.spotPID && !r.spot:
		r.spot = true
	default:
		r.unknown = true
	}
}

// Only override the conservative process-name check after publication and
// when Desktop itself or its UI has a live connection to this exact server.
func desktopPrivate(pid int, r progress, socket string) bool {
	if pid <= 0 {
		return pid < 0
	}
	roles, ok := inspectDesktop(pid)
	return !ok || ((roles.main || roles.spot) && !roles.attached(pid, r, socket))
}

func inspectDesktop(pid int) (desktopRoles, bool) {
	var roles desktopRoles
	if !walkDesktop(pid, func(parent, child int, codex bool) {
		roles.observe(pid, parent, child, codex, desktopExecutable)
	}) || roles.unknown {
		return roles, false
	}
	return roles, true
}

// For an upgrade even a desktop without helpers must prove the actual peer.
func attachedDesktop(pid int, r progress, socket string) bool {
	roles, ok := inspectDesktop(pid)
	return ok && roles.attached(pid, r, socket)
}

func (roles desktopRoles) attached(pid int, r progress, socket string) bool {
	if r.Phase != "ready" || !serverChild(r.Job, r.Service) {
		return false
	}
	path, err := filepath.EvalSymlinks(socket)
	if err != nil {
		return false
	}
	for _, client := range append(roles.ui, pid) {
		if unixPeer(client, r.Service, path) && desktopPID() == pid && serverChild(r.Job, r.Service) {
			return true
		}
	}
	return false
}
