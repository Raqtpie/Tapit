package config_test

import (
	"os"
	"path/filepath"
	"tapit/internal/config"
	"testing"
)

func TestRelayAddressAndLocalListenerAreIndependent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "new")
	if _, err := config.InitWithRelay(home, "ws://outside.example"); err == nil {
		t.Fatal("accepted cleartext")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("created a profile before validation")
	}
	first, err := config.InitWithRelay(home, "[::1]:7788")
	if err != nil || first.Daemon.Relay != "[::1]:7788" {
		t.Fatal(first, err)
	}
	for _, addr := range []string{"wss://outside.example", "0.0.0.0:7789"} {
		if err := os.WriteFile(config.Path(home), []byte("daemon:\n  listen: "+addr+"\n  relay: wss://outside.example\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := config.Load(home); err == nil {
			t.Error("accepted non-loopback health listener")
		}
	}
}
