package agy

import (
	"context"

	"tapit/protocol/session"
)

// The slash menu is independent of native shell approval delegation.
func (c *Client) Commands(ctx context.Context, q session.CommandsRead) (session.Commands, error) {
	var empty session.Commands
	if !c.ReadCommands || !q.Valid() || !c.allowed(q.SessionID) {
		return empty, ErrUnavailable
	}
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return empty, err
	}
	list := r.Data.CommandList
	if list == nil || list.SessionID != q.SessionID || list.Project != q.Project ||
		r.Data.CommandResult != nil || !list.Valid() {
		return empty, ErrUnavailable
	}
	return *list, nil
}

func (c *Client) RunCommand(ctx context.Context, q session.RunCommand) (session.CommandResult, error) {
	var empty session.CommandResult
	if !c.ReadCommands || !q.Valid() || !q.Confirmed || !c.allowed(q.SessionID) {
		return empty, ErrUnavailable
	}
	// Submit exactly once. A missing receipt does not authorize retry as text.
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return empty, err
	}
	result := r.Data.CommandResult
	if result == nil || result.SessionID != q.SessionID || result.Project != q.Project ||
		result.ID != q.ID || !result.Started || result.Text != "" || r.Data.CommandList != nil || !result.Valid() {
		return empty, ErrUnavailable
	}
	return *result, nil
}
