package codex

import (
	"os"
	"path/filepath"
	"testing"
)

// Opt in with an existing trusted Tapit socket and a subscribed account.
// Only count the returned windows. Never log account or quota details.
func TestLiveCodexUsage(t *testing.T) {
	path := os.Getenv("TAPIT_CODEX_USAGE_SOCKET")
	if path == "" {
		t.Skip("set TAPIT_CODEX_USAGE_SOCKET to the absolute path of an existing shared App Server socket")
	}
	if !filepath.IsAbs(path) {
		t.Fatal("absolute socket path required")
	}
	c, err := dial(t.Context(), settings{Socket: path})
	if err != nil {
		t.Fatal(err)
	}
	defer c.shutdown()
	u := c.Usage(t.Context())
	if !u.Valid() {
		t.Fatal("no active subscription windows available")
	}
	t.Logf("verified %d active subscription windows", len(u.Windows))
}
