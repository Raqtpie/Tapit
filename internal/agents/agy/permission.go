package agy

import (
	"context"

	"tapit/protocol/permission"
)

// Keep the set of desktop presets separate from one-time tool decisions.
func desktopPreset(mode string) bool {
	return mode == "review" || mode == "auto" || mode == "turbo"
}

func (c *Client) preset(ctx context.Context, id, op string, body any) (permission.Snapshot, error) {
	var zero permission.Snapshot
	if !c.ReadPresets || !c.allowed(id) {
		return zero, ErrUnavailable
	}
	reply, err := c.call(ctx, op, body)
	p := reply.Data.Preset
	if err != nil {
		return zero, err
	}
	if p == nil || !p.Valid() || p.SessionID != id || p.Profile != "" || p.Sandbox != "" ||
		!desktopPreset(p.Mode) || (p.DefaultMode != "" && !desktopPreset(p.DefaultMode)) {
		return zero, ErrUnavailable
	}
	for _, mode := range p.Choices {
		if !c.SwitchPresets || !desktopPreset(mode) {
			return zero, ErrUnavailable
		}
	}
	return *p, nil
}

func (c *Client) Permissions(ctx context.Context, q permission.Read) (permission.Snapshot, error) {
	if !q.Valid() || (q.IncludeOrigin && !c.PresetOrigin) {
		return permission.Snapshot{}, ErrUnavailable
	}
	return c.preset(ctx, q.SessionID, q.Kind(), q)
}

func (c *Client) SetPermissions(ctx context.Context, q permission.Set) (permission.Snapshot, error) {
	if !q.Valid() || !c.SwitchPresets || !desktopPreset(q.Mode) || (q.IncludeOrigin && !c.PresetOrigin) {
		return permission.Snapshot{}, ErrUnavailable
	}
	p, err := c.preset(ctx, q.SessionID, q.Kind(), q)
	if err != nil {
		return permission.Snapshot{}, err
	}
	if p.Mode != q.Mode || p.Revision == q.Revision || (q.ResetToDefault && p.Origin != "project" && p.Origin != "global") {
		return permission.Snapshot{}, ErrUnavailable
	}
	return p, nil
}
