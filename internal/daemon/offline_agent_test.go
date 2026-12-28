package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"tapit/internal/agents"
	"tapit/internal/agents/agy"
)

func TestOfflineLinkIsDistinctFromDisconnect(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "agy")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	reg := agents.Registry{&agy.Adapter{Home: home}}
	marker := filepath.Join(root, "enabled")
	for _, id := range []string{"", "invalid", "projects", "823182d6-83a7-47d2-b465-dda67a9bb677", ""} {
		if id == "" {
			if err := os.Remove(marker); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(marker, []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
		got := snapshot(t.Context(), reg)
		if !got.Valid() {
			t.Fatal("invalid device snapshot")
		}
		if id == "" || id == "invalid" {
			if len(got.Agents) != 0 {
				t.Fatal("missing or invalid installation should be absent")
			}
		} else if len(got.Agents) != 1 || got.Agents[0].Name != "agy" ||
			got.Agents[0].Available || len(got.Agents[0].Capabilities) != 0 {
			t.Fatal("expected an offline agent with no capabilities")
		}
	}
}
