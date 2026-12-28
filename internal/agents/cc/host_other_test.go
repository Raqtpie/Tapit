//go:build !darwin

package cc

import "testing"

func TestDesktopHostUnavailable(t *testing.T) {
	if checkDesktopHost() == nil || desktopInstance(t.Context()) != "" || openDesktopURL(t.Context(), "") == nil {
		t.Fatal("unavailable host should not report a desktop instance or open URLs")
	}
	for _, path := range []string{"/tmp/demo", "/var/demo"} {
		if hostProjectPath(path) != path || hostInstallPath(path) != path {
			t.Errorf("unexpected macOS alias for %q", path)
		}
	}
}
