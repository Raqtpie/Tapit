package agy

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/internal/agents/worktree"
	"tapit/internal/display"
	"tapit/protocol"
	"tapit/protocol/session"
)

var _ agents.PanelReader = (*Client)(nil)

func (c *Client) Panel(ctx context.Context, q session.PanelRead) (session.Panel, error) {
	var empty session.Panel
	if !c.ReadPanel || !q.Valid() || !c.allowed(q.SessionID) {
		return empty, ErrUnavailable
	}
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return empty, err
	}
	p, err := c.panelResult(q, r.Data.Panel)
	if err != nil {
		return empty, err
	}
	if c.ReadChanges && c.sessionID == "projects" && q.Project != session.GeneralProject &&
		slices.ContainsFunc(p.Items, func(i session.PanelItem) bool { return i.Kind == "environment" }) {
		if err = c.panelWorkspace(ctx, &p); err != nil {
			return empty, err
		}
		if !p.Valid() {
			return empty, ErrUnavailable
		}
	}
	return p, nil
}

// A recorded workspace or branch is separate from the current Git checkout.
// Only the existing, narrower changes grant may resolve the local directory.
func (c *Client) panelWorkspace(ctx context.Context, panel *session.Panel) error {
	q := protocol.ChangesRead{SessionID: panel.SessionID, Scope: "workspace"}
	b, err := c.workspace(ctx, q)
	if err != nil {
		// Multi-folder projects can have recorded branches but no Git grant.
		return ctx.Err()
	}
	if b.Project != panel.Project {
		return ErrUnavailable
	}
	current := session.PanelItem{ID: "current", Status: "current"}
	if b.Repository != "" {
		// workspace has checked the Link receipt and both Git registrations.
		current.Kind, current.Title = "worktree", filepath.Base(b.Root)
	} else {
		branch, _, err := worktree.Inspect(ctx, b.Root)
		if err != nil || branch == "" {
			return ctx.Err()
		}
		after, err := c.workspace(ctx, q)
		if err != nil || after.Project != b.Project || after.Root != b.Root || after.Identity != b.Identity || after.Repository != "" {
			return ErrUnavailable
		}
		current.Kind, current.Title, current.Branch = "branch", branch, branch
	}
	if current.Valid() && display.SafePath(current.Title) {
		for i, old := range panel.Items {
			if old.Kind == current.Kind && old.Title == current.Title {
				panel.Items[i] = current
				return nil
			}
		}
		if len(panel.Items) == 256 {
			panel.Incomplete = true
		} else {
			panel.Items = append(panel.Items, current)
		}
	}
	return nil
}

func (c *Client) panelResult(q session.PanelRead, p *session.Panel) (session.Panel, error) {
	var empty session.Panel
	if p == nil || p.SessionID != q.SessionID || p.Project != q.Project || !p.Valid() {
		return empty, ErrUnavailable
	}
	items := p.Items[:0]
	for _, item := range p.Items {
		// A nested trajectory or a background task never grants access to
		// another conversation. Only the worker can identify a separate root.
		chat := item.Kind == "fork" || item.Kind == "parent" || item.Kind == "side" && !item.CanSend
		if item.CanOpen {
			id, err := uuid.Parse(item.SessionID)
			if c.sessionID != "projects" || !chat || item.Project != q.Project || err != nil || id.String() != item.SessionID {
				return empty, ErrUnavailable
			}
		}
		if item.URL != "" && (item.Kind != "source" && item.Kind != "pr" || strings.ContainsAny(item.URL, "?#")) {
			return empty, ErrUnavailable
		}
		path := item.Kind == "artifact" || item.Kind == "environment" || item.Kind == "branch"
		if path && !display.SafePath(item.Title) || !display.SafeText(item.Title) ||
			!display.SafeText(item.Detail) || !display.SafeText(item.URL) ||
			!display.SafeText(item.Branch) || !display.SafeText(item.Status) || !display.SafeText(item.ID) {
			p.Incomplete = true
			continue
		}
		items = append(items, item)
	}
	p.Items = items
	return *p, nil
}
