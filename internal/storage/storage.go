// Package storage selects the daemon's persistence backend.
// The relay must not import this package.
package storage

import (
	"context"
	"fmt"

	"tapit/internal/storage/postgres"
	"tapit/internal/storage/repository"
	"tapit/internal/storage/sqlite"
)

type Store = repository.Store

type Config struct {
	Driver string `yaml:"driver"`
	SQLite struct {
		Path string `yaml:"path"`
	} `yaml:"sqlite"`
	Postgres struct {
		DSN string `yaml:"dsn,omitempty"`
	} `yaml:"postgres,omitempty"`
}

func Open(ctx context.Context, cfg Config) (Store, error) {
	switch cfg.Driver {
	case "sqlite":
		return sqlite.Open(ctx, cfg.SQLite.Path)
	case "postgres":
		return postgres.Open(ctx, cfg.Postgres.DSN)
	default:
		return nil, fmt.Errorf("unknown storage driver %q", cfg.Driver)
	}
}
