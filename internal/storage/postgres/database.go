// Package postgres reserves the repository boundary for a future pgx driver.
package postgres

import (
	"context"
	"fmt"

	"tapit/internal/storage/repository"
)

// Open deliberately does not resolve, log, or connect to a DSN.
func Open(context.Context, string) (repository.Store, error) {
	return nil, fmt.Errorf("postgres: %w", repository.ErrDriverUnavailable)
}
