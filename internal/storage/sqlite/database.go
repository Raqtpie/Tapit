// Package sqlite implements local storage. Times use Unix milliseconds (UTC).
package sqlite

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	driver "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	repo "tapit/internal/storage/repository"
)

//go:embed migrations/*.sql
var migrations embed.FS

type queryer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type queries struct{ q queryer }
type database struct {
	queries
	db *sql.DB
}

var _ repo.Store = (*database)(nil)

func Open(ctx context.Context, path string) (repo.Store, error) {
	if path == "" {
		return nil, fmt.Errorf("sqlite path: %w", repo.ErrInvalid)
	}
	dsn := ":memory:"
	if path != ":memory:" {
		abs, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err := os.Lstat(abs)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("sqlite database must be a regular file")
		}
		p := filepath.ToSlash(abs)
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		dsn = (&url.URL{Scheme: "file", Path: p}).String()
	}
	db, err := sql.Open("sqlite", dsn+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// Serialize writes in this process. Apply per-connection pragmas via DSN.
	db.SetMaxOpenConns(1)
	if err = bootstrap(ctx, db, path != ":memory:"); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize sqlite: %w", err)
	}
	return &database{queries{db}, db}, nil
}

func bootstrap(ctx context.Context, db *sql.DB, file bool) error {
	if file {
		// Reject other applications' databases before enabling WAL or migrating.
		var appID, objects int
		if err := db.QueryRowContext(ctx, "SELECT application_id,(SELECT COUNT(*) FROM sqlite_schema) FROM pragma_application_id").Scan(&appID, &objects); err != nil {
			return err
		}
		if appID != 0x54415049 && (appID != 0 || objects != 0) {
			return errors.New("refusing to migrate a database not owned by Tapit")
		}
		if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
			return err
		}
	}
	files, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, files, goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	if _, err = provider.Up(ctx); err != nil {
		return err
	}
	// Also clear entries which expired while the daemon was offline.
	_, err = db.ExecContext(ctx, "DELETE FROM push_routes WHERE expires_at <= unixepoch('subsec') * 1000")
	return err
}

func (d *database) Close() error { return d.db.Close() }

func (d *database) Ping(ctx context.Context) error { return d.db.PingContext(ctx) }

func (d *database) WithinTx(ctx context.Context, fn func(repo.Repositories) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(queries{tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func translate(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return repo.ErrNotFound
	}
	var sqlErr *driver.Error
	if errors.As(err, &sqlErr) {
		switch sqlErr.Code() {
		case sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_UNIQUE:
			return fmt.Errorf("%w: duplicate key", repo.ErrConflict)
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, sqlite3.SQLITE_CONSTRAINT_CHECK, sqlite3.SQLITE_CONSTRAINT_NOTNULL:
			return fmt.Errorf("%w: constraint violation", repo.ErrInvalid)
		}
	}
	return err
}

func present(values ...string) bool {
	for _, s := range values {
		if strings.TrimSpace(s) == "" {
			return false
		}
	}
	return true
}

func timestamp(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func changed(result sql.Result, err, errorIfNone error) error {
	if err != nil {
		return translate(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errorIfNone
	}
	return nil
}

type scanner interface{ Scan(...any) error }

func list[T any](rows *sql.Rows, scan func(scanner) (T, error)) ([]T, error) {
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
