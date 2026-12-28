package sqlite

import (
	"context"
	"encoding/hex"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	repo "tapit/internal/storage/repository"
)

func validPushToken(platform, token string) bool {
	if len(token) == 0 || len(token) > 4096 || strings.Contains(token, "://") {
		return false
	}
	switch platform {
	case "fcm":
		for i := range len(token) {
			if token[i] < '!' || token[i] > '~' {
				return false
			}
		}
		return true
	case "apns":
		_, err := hex.DecodeString(token)
		return err == nil
	}
	return false
}

func (s queries) PutPush(ctx context.Context, l repo.Link, v repo.PushSubscription) error {
	if v.Link != (repo.Link{}) && v.Link != l || !validPushToken(v.Platform, v.Token) || !v.Approval && !v.Done {
		return repo.ErrInvalid
	}
	result, err := s.q.ExecContext(ctx, `INSERT INTO push_subscriptions(device_id,platform,token,approval,done)
 SELECT l.device_id,?,?,?,?`+matchingLink+`
 ON CONFLICT(device_id) DO UPDATE SET platform=excluded.platform,token=excluded.token,
 approval=excluded.approval,done=excluded.done`, v.Platform, v.Token, v.Approval, v.Done, l.DeviceID, l.PeerPin, l.Channel, l.Relay)
	return changed(result, err, repo.ErrConflict)
}

const pushOwner = `(SELECT l.device_id` + matchingLink + `)`

func (s queries) RemovePush(ctx context.Context, l repo.Link, platform, token string) error {
	if !validPushToken(platform, token) {
		return repo.ErrInvalid
	}
	result, err := s.q.ExecContext(ctx, `DELETE FROM push_subscriptions WHERE platform=? AND token=? AND device_id=`+pushOwner,
		platform, token, l.DeviceID, l.PeerPin, l.Channel, l.Relay)
	if err = changed(result, err, repo.ErrNotFound); err == repo.ErrNotFound {
		// Idempotent on an active link, including a delayed unregister after rotation.
		return s.CheckLink(ctx, l)
	}
	return err
}

func (s queries) ListPush(ctx context.Context) ([]repo.PushSubscription, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT l.device_id,l.peer_pin,l.channel,l.relay,p.platform,p.token,p.approval,p.done
 FROM (`+activeLinks+`) l JOIN push_subscriptions p ON p.device_id=l.device_id ORDER BY l.device_id`)
	if err != nil {
		return nil, err
	}
	return list(rows, func(row scanner) (repo.PushSubscription, error) {
		var v repo.PushSubscription
		err := row.Scan(&v.Link.DeviceID, &v.Link.PeerPin, &v.Link.Channel, &v.Link.Relay, &v.Platform, &v.Token, &v.Approval, &v.Done)
		return v, err
	})
}

func validPushTarget(s string, limit int) bool {
	return len(s) > 0 && len(s) <= limit && utf8.ValidString(s) && !strings.Contains(s, "://") &&
		!strings.ContainsFunc(s, unicode.IsSpace) && !strings.ContainsFunc(s, unicode.IsControl)
}

func (s queries) PutPushRoute(ctx context.Context, l repo.Link, v repo.PushRoute) error {
	expires := v.ExpiresAt.UnixMilli()
	if len(v.Route) != 32 || v.Route == v.SessionID || expires <= time.Now().UnixMilli() ||
		!validPushTarget(v.Agent, 128) || !validPushTarget(v.SessionID, 4096) {
		return repo.ErrInvalid
	}
	// The primary key binds each handle once. A collision must never redirect
	// a previously sent notification. The table enforces lowercase hex.
	result, err := s.q.ExecContext(ctx, `INSERT INTO push_routes(device_id,route,agent,session_id,expires_at)
 SELECT device_id,?,?,?,? FROM push_subscriptions WHERE device_id=`+pushOwner+` AND ? > unixepoch('subsec') * 1000`,
		v.Route, v.Agent, v.SessionID, expires, l.DeviceID, l.PeerPin, l.Channel, l.Relay, expires)
	return changed(result, err, repo.ErrConflict)
}

func (s queries) ResolvePushRoute(ctx context.Context, l repo.Link, route string) (repo.PushRoute, error) {
	var v repo.PushRoute
	var expires int64
	err := s.q.QueryRowContext(ctx, `SELECT route,agent,session_id,expires_at FROM push_routes
 WHERE route=? AND device_id=`+pushOwner+` AND expires_at > unixepoch('subsec') * 1000`,
		route, l.DeviceID, l.PeerPin, l.Channel, l.Relay).Scan(&v.Route, &v.Agent, &v.SessionID, &expires)
	if err != nil {
		return repo.PushRoute{}, translate(err)
	}
	v.ExpiresAt = timestamp(expires)
	return v, nil
}
