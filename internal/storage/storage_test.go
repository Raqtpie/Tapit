package storage_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tapit/internal/storage"
	r "tapit/internal/storage/repository"
)

func open(t *testing.T, path string) r.Store {
	t.Helper()
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = path
	s, err := storage.Open(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

var now = time.UnixMilli(1723456789000).UTC()

func TestMigrationAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "with #? 中文", "tapit.db")
	if runtime.GOOS == "windows" {
		path = filepath.Join(t.TempDir(), "with # 中文", "tapit.db")
	}
	id, err := r.NewID()
	must(t, err)
	if len(id) != 36 || id[14] != '7' {
		t.Fatal("expected UUIDv7")
	}
	s := open(t, path)
	must(t, s.Ping(ctx))
	d := r.Device{ID: id, Name: "My phone", CreatedAt: now}
	must(t, s.CreateDevice(ctx, d))
	if !errors.Is(s.CreateDevice(ctx, d), r.ErrConflict) {
		t.Fatal("duplicate device")
	}
	must(t, s.RevokeDevice(ctx, id, now))
	must(t, s.RevokeDevice(ctx, id, now.Add(time.Hour)))
	must(t, s.Close())
	s = open(t, path)
	got, err := s.Device(ctx, id)
	must(t, err)
	if got.RevokedAt == nil || !got.RevokedAt.Equal(now) {
		t.Fatal("revocation was lost or refreshed")
	}
	ds, err := s.ListDevices(ctx)
	must(t, err)
	if len(ds) != 1 {
		t.Fatal(ds)
	}
	if !errors.Is(s.RevokeDevice(ctx, "none", now), r.ErrNotFound) {
		t.Fatal("missing device")
	}
	st, err := os.Stat(path)
	must(t, err)
	if runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		t.Fatal("database is not private")
	}
}

func TestCurrentSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "schema.db")
	must(t, open(t, path).Close())
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	var version int
	must(t, db.QueryRow("SELECT MAX(version_id) FROM goose_db_version WHERE is_applied").Scan(&version))
	var tables string
	must(t, db.QueryRow("SELECT group_concat(name, ',') FROM (SELECT name FROM sqlite_schema WHERE type='table' AND name NOT LIKE 'sqlite_%' AND name != 'goose_db_version' ORDER BY name)").Scan(&tables))
	if version != 2 || tables != "agent_commands,device_links,devices,push_routes,push_subscriptions" {
		t.Fatalf("unexpected schema %d %s", version, tables)
	}
}

func TestDeviceAndLinkRollback(t *testing.T) {
	ctx := t.Context()
	s := open(t, ":memory:")
	device := r.Device{ID: "test", Name: "phone", CreatedAt: now}
	link := r.Link{DeviceID: device.ID, PeerPin: strings.Repeat("a", 64), Channel: strings.Repeat("b", 64)}
	write := func(tx r.Repositories) error {
		if err := tx.CreateDevice(ctx, device); err != nil {
			return err
		}
		return tx.CreateLink(ctx, link)
	}
	if err := s.WithinTx(ctx, write); !errors.Is(err, r.ErrInvalid) {
		t.Fatal("accepted a link without an invitation target", err)
	}
	if _, err := s.Device(ctx, device.ID); !errors.Is(err, r.ErrNotFound) {
		t.Fatal("partially committed pairing", err)
	}
	link.Relay = "127.0.0.1:7788"
	must(t, s.WithinTx(ctx, write))
	must(t, s.CheckLink(ctx, link))
}

func TestConcurrentCommandClaim(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "command.db")
	a, b := open(t, path), open(t, path)
	link := r.Link{DeviceID: "test", PeerPin: strings.Repeat("a", 64), Channel: strings.Repeat("b", 64), Relay: "127.0.0.1:7788"}
	must(t, a.CreateDevice(ctx, r.Device{ID: link.DeviceID, Name: "phone", CreatedAt: now}))
	must(t, a.CreateLink(ctx, link))
	gate, results := make(chan struct{}), make(chan error, 2)
	for _, db := range []r.Store{a, b} {
		go func() { <-gate; results <- db.ClaimCommand(ctx, link, "same") }()
	}
	close(gate)
	ok := 0
	for range 2 {
		if err := <-results; err == nil {
			ok++
		} else if !errors.Is(err, r.ErrConflict) {
			t.Fatal(err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d command owners", ok)
	}
}

func TestPostgresRefusesFallback(t *testing.T) {
	cfg := storage.Config{Driver: "postgres"}
	cfg.Postgres.DSN = "never-print-this"
	_, err := storage.Open(context.Background(), cfg)
	if !errors.Is(err, r.ErrDriverUnavailable) || strings.Contains(err.Error(), cfg.Postgres.DSN) {
		t.Fatal("postgres must fail closed without including the DSN")
	}
}

func TestUnrelatedDatabaseIsUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.db")
	external, err := sql.Open("sqlite", path)
	must(t, err)
	defer external.Close()
	_, err = external.Exec("CREATE TABLE example(id INTEGER PRIMARY KEY)")
	must(t, err)
	cfg := storage.Config{Driver: "sqlite"}
	cfg.SQLite.Path = path
	if db, err := storage.Open(t.Context(), cfg); err == nil {
		db.Close()
		t.Fatal("accepted unrelated database")
	}
	var n int
	must(t, external.QueryRow("SELECT COUNT(*) FROM sqlite_schema").Scan(&n))
	if n != 1 {
		t.Fatal("changed foreign schema")
	}
}
