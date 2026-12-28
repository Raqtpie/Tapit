package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tapit/internal/agents"
	"tapit/internal/cli"
	"tapit/internal/config"
	"tapit/internal/daemon"
	"tapit/internal/server"
	"tapit/internal/storage"
	r "tapit/internal/storage/repository"
)

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := cli.Run(t.Context(), args, &out, &out, "test")
	return out.String(), err
}

func success(t *testing.T, args ...string) string {
	t.Helper()
	out, err := run(t, args...)
	if err != nil {
		t.Fatal(err, out)
	}
	return out
}

func TestLifecycle(t *testing.T) {
	home := filepath.Join(t.TempDir(), "test profile")
	t.Setenv("TAPIT_HOME", home)
	if _, err := run(t, "status"); err == nil {
		t.Fatal("no configuration")
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("status created profile")
	}
	if !json.Valid([]byte(success(t, "--json", "scan"))) {
		t.Fatal("expected JSON scan")
	}
	if _, err := run(t, "connect", "--all"); !errors.Is(err, agents.ErrNotImplemented) {
		t.Fatal("fake connect", err)
	}
	if _, err := run(t, "pair"); err == nil {
		t.Fatal("pairing without an initialized profile")
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("side effect")
	}
	success(t, "init")
	if got := strings.TrimSpace(success(t, "devices", "--json")); got != "[]" {
		t.Fatal(got)
	}
	cfg, err := config.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(t.Context(), cfg.Storage)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = db.CreateDevice(t.Context(), r.Device{ID: "phone", Name: "demo", CreatedAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	success(t, "devices", "revoke", "phone")
	d, err := db.Device(t.Context(), "phone")
	if err != nil || d.RevokedAt == nil {
		t.Fatal("revocation", err)
	}
	if !strings.Contains(success(t, "devices"), "revoked") {
		t.Fatal("unexpected list")
	}
	success(t, "doctor")
	if _, err := run(t, "doctor", "--relay", "0.0.0.0:3123"); err == nil {
		t.Fatal("non-loopback probe")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- daemon.Serve(ctx, db, home, "127.0.0.1:0", func(s string) { ready <- s }) }()
	select {
	case addr := <-ready:
		if daemon.Reachable(t.Context(), t.TempDir(), addr) {
			t.Fatal("accepted another profile's daemon")
		}
		if !daemon.Reachable(t.Context(), home, addr) {
			t.Fatal("unreachable local daemon")
		}
	case err := <-done:
		t.Fatal("daemon startup", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no daemon")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("daemon did not shut down")
	}
}

func TestConfigPreserved(t *testing.T) {
	pristine := filepath.Join(t.TempDir(), "other")
	t.Setenv("TAPIT_HOME", pristine)
	home := t.TempDir()
	path := config.Path(home)
	data := "# preserve\nstorage:\n  driver: sqlite\n  sqlite:\n    path: local/state.db\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		success(t, "init", "--home", home)
	}
	if v, err := os.ReadFile(path); err != nil || string(v) != data {
		t.Fatal("config overwritten")
	}
	if _, err := os.Stat(filepath.Join(home, "local", "state.db")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pristine); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("flag precedence")
	}
	for _, s := range []string{
		"storage:\n  driver: postgres\n  postgres:\n    dsn: placeholder-never-print\n",
		"storage:\n  driver: sqlite\n  sqlite:\n    path: unexpected.db\nunknown: placeholder-never-print\n",
		"daemon:\n  listen: 0.0.0.0:80\nstorage:\n  driver: sqlite\n  sqlite:\n    path: unexpected.db\n",
	} {
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		out, err := run(t, "init", "--home", home)
		if err == nil || strings.Contains(out+err.Error(), "placeholder-never-print") {
			t.Fatal("config not rejected safely")
		}
	}
	if _, err := os.Stat(filepath.Join(home, "unexpected.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected database")
	}
}

func TestPairTimeoutCleansQR(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAPIT_HOME", home)
	success(t, "init")
	path := filepath.Join(home, "invite.png")
	// Use a real loopback relay, but no phone, so the invitation actually expires.
	hub := server.New()
	srv := httptest.NewServer(hub.Handler())
	defer srv.Close()
	defer hub.Close()
	out, err := run(t, "pair", "--qr-file", path, "--relay", srv.Listener.Addr().String(), "--ttl", "1s", "--json")
	if err == nil || !strings.Contains(err.Error(), "expired") || !strings.Contains(out, "waiting") || strings.Contains(out, "tapit://") {
		t.Fatal("unexpected timeout behavior")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale QR image")
	}
	if got := strings.TrimSpace(success(t, "devices", "--json")); got != "[]" {
		t.Fatal("timeout left authorized device")
	}
	if err := os.WriteFile(path, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "pair", "--qr-file", path); err == nil {
		t.Fatal("overwrote QR destination")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "preserve" {
		t.Fatal("modified existing file")
	}
}

func TestNewProfileWSS(t *testing.T) {
	home := filepath.Join(t.TempDir(), "profile")
	t.Setenv("TAPIT_HOME", home)
	const addr = "wss://relay.example/dir/v1/relay"
	success(t, "init", "--relay", addr)
	success(t, "init", "--relay", addr)
	before, err := os.ReadFile(config.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, "init", "--relay", "wss://different.example"); err == nil {
		t.Fatal("ignored explicit conflict")
	}
	success(t, "init")
	after, err := os.ReadFile(config.Path(home))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("changed existing config")
	}
	cfg, err := config.Load(home)
	if err != nil || cfg.Daemon.Relay != addr || cfg.Daemon.Listen != "127.0.0.1:7789" {
		t.Fatal(cfg, err)
	}
	for _, command := range []string{"pair", "doctor", "daemon"} {
		if _, err := run(t, command, "--relay", "wss://private@relay.example"); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("expected redacted error", command, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "identity.pem")); !os.IsNotExist(err) {
		t.Fatal("created identity for invalid relay")
	}
}
func TestGeneralFlagsRejectAmbiguousScopes(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unused")
	t.Setenv("TAPIT_HOME", home)
	for _, args := range [][]string{
		{"--all", "--general"},
		{"--all", "--general-dir", "/unused"},
		{"codex", "--general", "--native-create"},
		{"cc", "--general", "--native-create"},
		{"agy", "--general-dir", "/unused"},
		{"agy", "--session", "test", "--native-create", "--general"},
		{"cc", "--general-dir="},
		{"codex", "--general-dir", "   "},
	} {
		if _, err := run(t, append([]string{"connect"}, args...)...); err == nil || !strings.Contains(err.Error(), "--general") {
			t.Fatalf("accepted or wrong error %q %v", args, err)
		}
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid scope modified a profile")
	}
}

func TestCCModelOriginScope(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unused")
	t.Setenv("TAPIT_HOME", home)
	for _, args := range [][]string{
		{"--all", "--model-origin", "https://gateway.example"},
		{"agy", "--model-origin", "https://gateway.example"},
		{"codex", "--model-origin", "https://gateway.example"},
		{"cc", "--model-origin="},
		{"cc", "--model-origin", "https://private@gateway.example"},
		{"cc", "--model-origin", "https://gateway.example/v1/models?private"},
	} {
		_, err := run(t, append([]string{"connect"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "--model-origin") || strings.Contains(err.Error(), "private") {
			t.Fatal("wrong model origin rejection", err)
		}
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid model origin modified a profile")
	}
}

func TestPermissionDelegationRequiresSupportedAgent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unused")
	t.Setenv("TAPIT_HOME", home)
	for _, who := range []string{"--all", "invalid"} {
		if _, err := run(t, "connect", who, "--permission-switch"); err == nil || !strings.Contains(err.Error(), "--permission-switch") {
			t.Fatalf("unexpected grant %s %v", who, err)
		}
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid grant modified a profile")
	}
}

func TestConnectScopeValidationBeforeProfileCreation(t *testing.T) {
	home := filepath.Join(t.TempDir(), "unused")
	t.Setenv("TAPIT_HOME", home)
	absolute := t.TempDir()
	for _, tc := range [][]string{
		{"connect", "cc", "--write-root", absolute},
		{"connect", "agy", "--write-root", "relative"},
		{"connect", "codex", "--write-root", ""},
		{"connect", "--all", "--write-root", absolute},
		{"connect", "--all", "--desktop-modes"},
		{"connect", "--all", "--redact-titles"},
		{"connect", "--all", "--edit-root", absolute},
		{"connect", "cc", "--command-root", absolute},
		{"connect", "agy", "--command-root", "relative"},
		{"connect", "cc", "--command-root", "."},
		{"connect", "codex", "--command-root", absolute},
		{"connect", "--all", "--command-root", absolute},
		{"connect", "agy", "--stop-all"},
		{"connect", "--all"},
		{"disconnect", "--all"},
	} {
		if _, err := run(t, tc...); err == nil || len(tc) > 2 && !strings.Contains(err.Error(), tc[2]) {
			t.Errorf("invalid combination %q: %v", tc, err)
		}
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid command created a profile")
	}
}
