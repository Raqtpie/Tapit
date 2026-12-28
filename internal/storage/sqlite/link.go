package sqlite

import (
	"context"
	"encoding/hex"

	repo "tapit/internal/storage/repository"
)

func (s queries) CreateLink(ctx context.Context, v repo.Link) error {
	if !present(v.DeviceID, v.Relay) {
		return repo.ErrInvalid
	}
	for _, x := range []string{v.Channel, v.PeerPin} {
		if _, err := hex.DecodeString(x); err != nil || len(x) != 64 {
			return repo.ErrInvalid
		}
	}
	result, err := s.q.ExecContext(ctx, `INSERT INTO device_links(device_id,peer_pin,channel,relay)
 SELECT id,?,?,? FROM devices WHERE id=? AND revoked_at IS NULL`, v.PeerPin, v.Channel, v.Relay, v.DeviceID)
	return changed(result, err, repo.ErrConflict)
}

const activeLinks = `SELECT l.device_id,l.peer_pin,l.channel,l.relay FROM device_links l
 JOIN devices d ON d.id=l.device_id WHERE d.revoked_at IS NULL`

// Embed the full link check in each authenticated write, including requests
// racing a revocation issued by another process.
const matchingLink = ` FROM device_links l JOIN devices d ON d.id=l.device_id
 WHERE l.device_id=? AND l.peer_pin=? AND l.channel=? AND l.relay=? AND d.revoked_at IS NULL`

func (s queries) ActiveLinks(ctx context.Context) ([]repo.Link, error) {
	rows, err := s.q.QueryContext(ctx, activeLinks)
	if err != nil {
		return nil, err
	}
	return list(rows, func(row scanner) (repo.Link, error) {
		var l repo.Link
		err := row.Scan(&l.DeviceID, &l.PeerPin, &l.Channel, &l.Relay)
		return l, err
	})
}

func (s queries) CheckLink(ctx context.Context, v repo.Link) error {
	var ok int
	return translate(s.q.QueryRowContext(ctx, "SELECT 1"+matchingLink, v.DeviceID, v.PeerPin, v.Channel, v.Relay).Scan(&ok))
}

// ClaimCommand prevents duplicate delivery even if a caller reconnects. A
// command whose result is unknown must be reconciled rather than retried.
func (s queries) ClaimCommand(ctx context.Context, l repo.Link, id string) error {
	if !present(id) || len(id) > 128 {
		return repo.ErrInvalid
	}
	r, err := s.q.ExecContext(ctx, `INSERT INTO agent_commands(device_id,request_id,created_at)
 SELECT l.device_id,?,unixepoch()`+matchingLink, id, l.DeviceID, l.PeerPin, l.Channel, l.Relay)
	return changed(r, err, repo.ErrConflict)
}
