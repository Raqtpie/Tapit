package cc

import "testing"

func TestDesktopHostPaths(t *testing.T) {
	if err := checkDesktopHost(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, project, install string }{
		{"/tmp/demo", "/private/tmp/demo", "/private/tmp/demo"},
		{"/var/demo", "/var/demo", "/private/var/demo"},
		{"/tmp", "/tmp", "/tmp"},
		{"/tmp2/demo", "/tmp2/demo", "/tmp2/demo"},
		{"/variable", "/variable", "/variable"},
		{"/private/tmp/demo", "/private/tmp/demo", "/private/tmp/demo"},
		{"/private/var/demo", "/private/var/demo", "/private/var/demo"},
	} {
		if project, install := hostProjectPath(tc.path), hostInstallPath(tc.path); project != tc.project || install != tc.install {
			t.Errorf("%q: discovery %q, install %q, want %q and %q", tc.path, project, install, tc.project, tc.install)
		}
	}
}
