package codex

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"
)

func DefaultSocket(home string) string { return filepath.Join(home, "codex.sock") }

// Worker only inspects the existing registration. A live upgrade uses a
// separate coordinator so the initiating thread can itself become idle.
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

// The one-use handoff is written only at normal shutdown. No conversation
// identifiers, titles, contents or outstanding approvals are persisted.
type handoff struct {
	Boot       int64
	Generation string
	Armed      bool
}

func (h handoff) eligible(boot int64, generation string) bool {
	return h.Boot > 0 && h.Boot < boot && generation != "" && h.Generation == generation && h.Armed
}

const (
	maxSampleAge = 10 * time.Second
	// macOS can take longer to stop a login session than to close the UI.
	// During that interval require continuous live checks of the *same* set.
	maxClosingInterval = 60 * time.Second
)

// IDs are retained in memory only, to detect changes during logout.
type sample struct {
	threads  []string
	when     time.Time
	attached time.Time
}

func (s sample) observe(ids []string, attached bool, now time.Time) sample {
	if len(ids) == 0 {
		return sample{}
	}
	if attached {
		return sample{threads: ids, when: now, attached: now}
	}
	if !s.fresh(now) || !slices.Equal(ids, s.threads) {
		return sample{}
	}
	s.when = now
	return s
}

func (s sample) fresh(now time.Time) bool {
	return !s.when.IsZero() && !s.attached.IsZero() && !now.Before(s.when) && !s.when.Before(s.attached) &&
		now.Sub(s.when) <= maxSampleAge && now.Sub(s.attached) <= maxClosingInterval
}

func (s sample) save(boot int64, generation string, now time.Time) handoff {
	if boot <= 0 || generation == "" || len(s.threads) == 0 || !s.fresh(now) {
		return handoff{}
	}
	for _, id := range s.threads {
		if nativeID(prefix+id) == "" {
			return handoff{}
		}
	}
	return handoff{Boot: boot, Generation: generation, Armed: true}
}

// Treat only a dropped transport or a timed-out read as a missing response.
// In particular a valid "active" reply must veto even a simultaneous TERM.
var errIdleInterrupted = errors.New("idle check lost its transport or timed out")

func (c *client) idleCall(ctx context.Context, method string, params object, result any) error {
	if err := c.call(ctx, method, params, result); err != nil {
		if ctx.Err() != nil || !c.connected() {
			return errors.Join(errBusy, errIdleInterrupted)
		}
		return errBusy
	}
	return nil
}

// At shutdown the server may lose its socket just before launchd signals the
// worker. Only keep the previous sample if both belong to the same shutdown.
// Neither the evidence timestamp nor the list of threads can be refreshed here.
func (s sample) afterFailure(ctx context.Context, err error, grace time.Duration) sample {
	if errors.Is(err, errIdleInterrupted) && s.fresh(time.Now()) {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return s
		case <-timer.C:
		}
	}
	return sample{}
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

// Only a stable, nonempty set of exclusively authorized idle conversations
// qualifies for automatic reopening. Disconnect and live handoff use nil scope, so Tapit
// checks for active work across the whole service even outside the grant.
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
