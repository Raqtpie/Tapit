package codex

import (
	"context"
	"errors"

	"tapit/protocol/session"
)

// Use only process IDs issued by App Server for the addressed thread, never
// OS PIDs. A terminal created after the snapshot is outside this decision.
type terminal struct{ ProcessID, Cwd string }
type stopTarget struct {
	thread, turn string
	terminals    []terminal
}

func (c *client) terminals(ctx context.Context, id string, p project) ([]terminal, error) {
	params := object{"threadId": id, "limit": 100}
	var out []terminal
	for {
		var r page[terminal]
		if err := c.call(ctx, "thread/backgroundTerminals/list", params, &r); err != nil {
			return nil, err
		}
		for _, term := range r.Data {
			if term.Cwd != p.Dir || term.ProcessID == "" {
				return nil, errUnavailable
			}
			out = append(out, term)
		}
		if r.NextCursor == "" {
			return out, nil
		}
		if params["cursor"] == r.NextCursor {
			return nil, errUnavailable
		}
		params["cursor"] = r.NextCursor
	}
}

func (c *client) stopAll(ctx context.Context, s *state, id string, q session.Stop) error {
	if !c.cfg.StopAll {
		return errUnavailable
	}
	targets := []stopTarget{{thread: id}}
	children := object{"ancestorThreadId": id, "currentAccountOnly": true, "sourceKinds": []string{"subAgentThreadSpawn", "subAgent"}, "modelProviders": []string{}, "limit": 100}
	var related page[thread]
	if err := c.call(ctx, "thread/list", children, &related); err != nil || related.NextCursor != "" {
		return errUnavailable
	}
	// Never expand the operation to a different project or an unrelated thread.
	visited := map[string]bool{id: true}
	for {
		count := len(visited)
		for _, row := range related.Data {
			if visited[row.ID] || !visited[row.ParentThreadID] || nativeID(prefix+row.ID) == "" {
				continue
			}
			if row.Cwd != s.project.Dir || (row.ProjectID != "" && row.ProjectID != s.project.Native) {
				return errUnavailable
			}
			visited[row.ID] = true
			targets = append(targets, stopTarget{thread: row.ID})
		}
		if len(visited) == count {
			break
		}
	}
	if len(visited) != len(related.Data)+1 {
		return errUnavailable
	}
	// Persisted descendants may already be unloaded. Terminal APIs only
	// accept live threads, and a stop must never start a dormant child.
	if len(targets) > 1 {
		loaded := map[string]bool{}
		params := object{"limit": 100}
		for {
			var rows page[string]
			if err := c.call(ctx, "thread/loaded/list", params, &rows); err != nil {
				return err
			}
			for _, tid := range rows.Data {
				loaded[tid] = true
			}
			if rows.NextCursor == "" {
				break
			}
			if rows.NextCursor == params["cursor"] {
				return errUnavailable
			}
			params["cursor"] = rows.NextCursor
		}
		active := targets[:1]
		for _, t := range targets[1:] {
			if loaded[t.thread] {
				active = append(active, t)
			}
		}
		targets = active
	}
	for i := range targets {
		t := &targets[i]
		latest, err := c.turns(ctx, t.thread, 1, "")
		if err != nil {
			return err
		}
		if len(latest.Data) == 0 {
			if i == 0 {
				return errUnavailable
			}
			continue
		}
		live := latest.Data[0]
		if i == 0 && live.ID != q.TurnID {
			return errUnavailable
		}
		if live.Status == "inProgress" {
			t.turn = live.ID
		}
		t.terminals, err = c.terminals(ctx, t.thread, s.project)
		if err != nil {
			return err
		}
	}
	var failures []error
	for i := len(targets) - 1; i >= 0; i-- {
		t := targets[i]
		if t.turn != "" {
			err := c.call(ctx, "turn/interrupt", object{"threadId": t.thread, "turnId": t.turn}, nil)
			if err != nil {
				failures = append(failures, err)
			}
		}
		for _, term := range t.terminals {
			var result struct{ Terminated bool }
			err := c.call(ctx, "thread/backgroundTerminals/terminate", object{"threadId": t.thread, "processId": term.ProcessID}, &result)
			if err != nil || !result.Terminated {
				// Interruption may already have terminated this command.
				left, e := c.terminals(ctx, t.thread, s.project)
				if e != nil {
					failures = append(failures, e)
				}
				for _, x := range left {
					if x.ProcessID == term.ProcessID {
						failures = append(failures, errUnavailable)
					}
				}
			}
		}
	}
	return errors.Join(failures...)
}
