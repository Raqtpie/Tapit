package sqlite

import (
	"context"
	"database/sql"
	"time"

	repo "tapit/internal/storage/repository"
)

func (s queries) CreateDevice(ctx context.Context, d repo.Device) error {
	if !present(d.ID, d.Name) || d.CreatedAt.IsZero() || d.RevokedAt != nil {
		return repo.ErrInvalid
	}
	_, err := s.q.ExecContext(ctx, "INSERT INTO devices(id,name,created_at) VALUES(?,?,?)", d.ID, d.Name, d.CreatedAt.UnixMilli())
	return translate(err)
}

func scanDevice(row scanner) (repo.Device, error) {
	var d repo.Device
	var created int64
	var revoked sql.NullInt64
	err := row.Scan(&d.ID, &d.Name, &created, &revoked)
	if err != nil {
		return d, translate(err)
	}
	d.CreatedAt = timestamp(created)
	if revoked.Valid {
		v := timestamp(revoked.Int64)
		d.RevokedAt = &v
	}
	return d, nil
}

func (s queries) Device(ctx context.Context, id string) (repo.Device, error) {
	return scanDevice(s.q.QueryRowContext(ctx, "SELECT id,name,created_at,revoked_at FROM devices WHERE id=?", id))
}

func (s queries) ListDevices(ctx context.Context) ([]repo.Device, error) {
	rows, err := s.q.QueryContext(ctx, "SELECT id,name,created_at,revoked_at FROM devices ORDER BY created_at,id")
	if err != nil {
		return nil, err
	}
	return list(rows, scanDevice)
}

func (s queries) RevokeDevice(ctx context.Context, id string, now time.Time) error {
	if !present(id) || now.IsZero() {
		return repo.ErrInvalid
	}
	result, err := s.q.ExecContext(ctx, "UPDATE devices SET revoked_at=COALESCE(revoked_at,?) WHERE id=?", now.UnixMilli(), id)
	return changed(result, err, repo.ErrNotFound)
}
