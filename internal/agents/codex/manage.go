package codex

import (
	"context"
	"strings"

	"golang.org/x/mod/semver"
	"tapit/protocol/session"
)

// The v2 initialize response reports the server build, not an RPC inventory.
// These operations are in the non-experimental schema of this release line.
// Never probe a possibly destructive method to find out if it exists.
func supportsManagement(userAgent string) bool {
	name, _, _ := strings.Cut(userAgent, " (")
	i := strings.LastIndexByte(name, '/')
	if i < 1 {
		return false
	}
	v := "v" + name[i+1:]
	return semver.Major(v) == "v0" && semver.Compare(v, "v0.180.0-alpha.5.1") >= 0
}

func (c *client) manageable(p project, t thread) bool {
	if !c.management || !p.matches(t) || t.ProjectID != p.Native ||
		(string(t.Source) != `"appServer"` && string(t.Source) != `"vscode"`) ||
		(t.Status.Type != "idle" && t.Status.Type != "notLoaded") || len(t.Status.ActiveFlags) != 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.states[t.ID]
	return s == nil || s.project.sameBinding(p) && !s.replaying && !s.reviewing && s.status != "running" &&
		len(s.pending) == 0 && len(s.questions) == 0 && len(s.deferred) == 0
}

// For a destructive operation an ambiguous, malformed or truncated page is
// never proof of membership or absence. Do not filter out unexpected rows.
func (c *client) managementRow(ctx context.Context, id string, archived bool) (thread, error) {
	var rows page[thread]
	params := object{"currentAccountOnly": true, "archived": archived, "includedThreadIds": []string{id},
		"modelProviders": []string{}, "sourceKinds": []string{"vscode", "appServer"}, "useStateDbOnly": true}
	if err := c.call(ctx, "thread/list", params, &rows); err != nil || rows.Data == nil || rows.NextCursor != "" ||
		len(rows.Data) > 1 || len(rows.Data) == 1 && rows.Data[0].ID != id {
		return thread{}, errUnavailable
	}
	if len(rows.Data) == 0 {
		return thread{}, nil
	}
	return rows.Data[0], nil
}

func (c *client) Manage(ctx context.Context, q session.Manage) error {
	id := nativeID(q.SessionID)
	if !c.management || !q.Valid() || id == "" {
		return errUnavailable
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	scope, err := c.projectScope(ctx)
	if err != nil {
		return err
	}
	row, err := c.managementRow(ctx, id, false)
	if err != nil || row.ID != id {
		return errUnavailable
	}
	p, ok := c.indexFor(ctx, scope, id).resolve(row)
	if !ok || p.ID != q.Project || !c.manageable(p, row) {
		return errUnavailable
	}
	if !c.cfg.DiscoverProjects {
		root := p.Dir
		if p.worktreeRoot != "" {
			root = p.worktreeRoot
		}
		native, e := c.lookup(ctx, root)
		if e != nil || native.ID != p.Native {
			return errUnavailable
		}
	}
	if row.Status.Type == "idle" {
		terminals, e := c.terminals(ctx, id, p)
		if e != nil || len(terminals) != 0 {
			return errUnavailable
		}
		var queue page[struct{}]
		if e := c.call(ctx, "thread/queue/list", object{"threadId": id, "limit": 1}, &queue); e != nil || queue.Data == nil || len(queue.Data) != 0 || queue.NextCursor != "" {
			return errUnavailable
		}
	}
	// A dormant thread may have an unfinished turn on disk. Check only
	// metadata, without resuming it or subscribing to a pending request.
	var latest page[turn]
	if err := c.call(ctx, "thread/turns/list", object{"threadId": id, "itemsView": "notLoaded", "sortDirection": "desc", "limit": 1}, &latest); err != nil ||
		len(latest.Data) != 1 || latest.Data[0].ID == "" {
		return errUnavailable
	}
	switch latest.Data[0].Status {
	case "completed", "failed", "interrupted":
	default:
		return errUnavailable
	}
	var read struct{ Thread thread }
	if err := c.call(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, &read); err != nil || read.Thread.ID != id ||
		!p.valid() || !c.manageable(p, read.Thread) || ctx.Err() != nil {
		return errUnavailable
	}
	// thread/read also returns archived conversations. Verify membership
	// again after the intervening status checks.
	current, err := c.managementRow(ctx, id, false)
	if err != nil || current.ID != id || !c.manageable(p, current) || current.Status.Type != row.Status.Type || ctx.Err() != nil {
		return errUnavailable
	}
	// No retries or alternate APIs, even if the response is lost. Send only
	// the original native ID, never side chats, child IDs or filesystem paths.
	var ack *struct{}
	if q.Action == "rename" {
		if err := c.call(ctx, "thread/name/set", object{"threadId": id, "name": q.Title}, &ack); err != nil || ack == nil {
			return errUnavailable
		}
		named, err := c.managementRow(ctx, id, false)
		if err != nil || named.ID != id || !p.matches(named) || named.ProjectID != p.Native || named.Name != q.Title {
			return errUnavailable
		}
		return nil
	}
	err = c.call(ctx, "thread/"+q.Action, object{"threadId": id}, &ack)
	c.mu.Lock()
	delete(c.states, id)
	c.mu.Unlock()
	if err != nil || ack == nil {
		return errUnavailable
	}
	active, err := c.managementRow(ctx, id, false)
	if err != nil || active.ID != "" {
		return errUnavailable
	}
	archived, err := c.managementRow(ctx, id, true)
	if err != nil {
		return err
	}
	if q.Action == "archive" {
		if archived.ID != id || archived.Cwd != p.Dir || archived.ProjectID != p.Native {
			return errUnavailable
		}
	} else if archived.ID != "" {
		return errUnavailable
	}
	return nil
}
