package codex

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
)

func DefaultSocket(home string) string { return filepath.Join(home, "codex.sock") }

// Worker only inspects the existing registration. Upgrades stage files and
// never arrange a later restart.
func Worker(ctx context.Context, home string, idle bool) (path, active string, err error) {
	a := &Adapter{Home: home}
	s, e := a.config()
	if e != nil {
		return "", "", e
	}
	if !s.Managed {
		return "", "external", nil
	}
	return managedWorker(ctx, home, s, idle)
}

var errBusy = errors.New("Codex has active work, a pending approval or an unknown state; finish it before maintenance")

func (c *client) idleCall(ctx context.Context, method string, params object, result any) error {
	if err := c.call(ctx, method, params, result); err != nil {
		return errBusy
	}
	return nil
}

// loadedIDs describes the live set, which can be much smaller than the
// project history. Fail closed on invalid pages, cycles and duplicate IDs.
func (c *client) loadedIDs(ctx context.Context) ([]string, error) {
	params := object{"limit": 50}
	seen := make(map[string]bool)
	var ids []string
	for {
		var loaded page[string]
		if err := c.idleCall(ctx, "thread/loaded/list", params, &loaded); err != nil {
			return nil, err
		}
		if loaded.Data == nil || len(ids)+len(loaded.Data) > 500 {
			return nil, errBusy
		}
		for _, id := range loaded.Data {
			if nativeID(prefix+id) == "" {
				return nil, errBusy
			}
			ids = append(ids, id)
		}
		next := loaded.NextCursor
		if next == "" {
			break
		}
		if len(loaded.Data) == 0 || seen[next] {
			return nil, errBusy
		}
		seen[next] = true
		params["cursor"] = next
	}
	slices.Sort(ids)
	for i := 1; i < len(ids); i++ {
		if ids[i] == ids[i-1] {
			return nil, errBusy
		}
	}
	return ids, nil
}

// Legacy upgrade checks include every active thread, even outside a phone grant.
func (c *client) idle(ctx context.Context, scope []project) ([]string, error) {
	ids, err := c.loadedIDs(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		var r struct{ Thread thread }
		if err := c.idleCall(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, &r); err != nil {
			return nil, err
		}
		if r.Thread.ID != id || r.Thread.Status.Type != "idle" || len(r.Thread.Status.ActiveFlags) != 0 {
			return nil, errBusy
		}
		if scope != nil && !slices.ContainsFunc(scope, func(p project) bool {
			return p.matches(r.Thread) && p.valid()
		}) {
			return nil, errBusy
		}
		var background page[terminal]
		if err := c.idleCall(ctx, "thread/backgroundTerminals/list", object{"threadId": id, "limit": 1}, &background); err != nil {
			return nil, err
		}
		if background.Data == nil || len(background.Data) != 0 || background.NextCursor != "" {
			return nil, errBusy
		}
		if scope == nil && c.management {
			var queue page[struct{}]
			if err := c.idleCall(ctx, "thread/queue/list", object{"threadId": id, "limit": 1}, &queue); err != nil {
				return nil, err
			}
			if queue.Data == nil || len(queue.Data) > 0 || queue.NextCursor != "" {
				return nil, errBusy
			}
		}
	}
	after, err := c.loadedIDs(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(ids, after) {
		return nil, errBusy
	}
	return ids, nil
}
