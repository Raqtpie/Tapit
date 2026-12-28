//go:build darwin && cc_offline

package cc

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/skip2/go-qrcode"
	"tapit/internal/agents"
	"tapit/internal/daemon"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/server"
	"tapit/internal/storage"
	"tapit/internal/transport/relay"
)

// Explicit opt-in for Android acceptance. The relay, pairing and desktop
// adapter are real, but their identity and database are disposable.
func dynamicPhone(t *testing.T, ctx context.Context, a *Adapter, dir string) func(string) {
	t.Helper()
	if !filepath.IsAbs(dir) || os.Mkdir(dir, 0700) != nil {
		t.Fatal("select a fresh, private fixture directory")
	}
	hub := server.New()
	srv := httptest.NewServer(hub.Handler())
	t.Cleanup(func() { hub.Close(); srv.Close() })
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = ":memory:"
	db, err := storage.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	home := t.TempDir()
	id, err := security.Identity(home)
	if err != nil {
		t.Fatal(err)
	}
	addr := srv.Listener.Addr().String()
	inv, err := pairing.New(id, addr, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "invite.png")
	if err = qrcode.WriteFile(inv.URI(), qrcode.Medium, 640, file); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(file)
	t.Log("PHONE_PAIR local relay", addr)
	if _, err = inv.Run(ctx, id, db); err != nil {
		t.Fatal("pairing not completed")
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		daemon.Manage(run, db, id, relay.Client{Home: home}, agents.Registry{a})
	}()
	t.Cleanup(func() { stop(); <-done })
	return func(phase string) {
		t.Log("PHONE_WAIT", phase)
		for {
			path := filepath.Join(dir, "next")
			if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() && st.Size() == 0 {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("phone test timed out")
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
}
