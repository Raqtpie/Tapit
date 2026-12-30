//go:build darwin && cgo

package codex

import "os"

// An unrecognised option could itself contain private text. Store only a
// fixed reason and process identities, separately from the login helper's
// status, which is also an upgrade receipt.
type bridgeDiagnostic struct {
	Code, Generation        string
	Boot                    int64
	Desktop, Parent, Server int
}

func (d dock) noteUnknownFlag(generation string, desktop, parent int) {
	_ = atomicRecord(d.file("diagnostic.json"), bridgeDiagnostic{
		Code: "unsupported-flag", Generation: generation, Boot: bootTime(),
		Desktop: desktop, Parent: parent, Server: os.Getpid(),
	})
}

func (d dock) privateStatus(generation string, desktop int, boot int64) string {
	path := d.file("diagnostic.json")
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && bridgePrivate(st) {
		v, err := readRecord[bridgeDiagnostic](path)
		if err == nil && v.matches(generation, desktop, boot) && bridgeUI(desktop, v.Parent) &&
			serverChild(v.Parent, v.Server) && desktopExecutable(v.Server) == bundledCLI {
			return v.Code
		}
	}
	return "private"
}

func (v bridgeDiagnostic) matches(generation string, desktop int, boot int64) bool {
	return v.Code == "unsupported-flag" && generation != "" && generation == v.Generation &&
		desktop > 1 && v.Desktop == desktop && v.Parent > 1 && v.Server > 1 && boot > 0 && boot == v.Boot
}
