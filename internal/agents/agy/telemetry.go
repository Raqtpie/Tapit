package agy

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/internal/agents/stepdetail"
	"tapit/internal/agents/workdiff"
	"tapit/internal/agents/worktree"
	"tapit/internal/platform/fsutil"
	"tapit/protocol"
)

var (
	_ agents.StepReader    = (*Client)(nil)
	_ agents.ContextReader = (*Client)(nil)
	_ agents.ChangesReader = (*Client)(nil)
)

func (c *Client) Steps(ctx context.Context, q protocol.StepsRead) (protocol.SessionSteps, error) {
	var empty protocol.SessionSteps
	if !c.ReadSteps || !q.Valid() || !c.allowed(q.SessionID) {
		return empty, ErrUnavailable
	}
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return empty, err
	}
	page := r.Data.Timeline
	if page == nil || page.SessionID != q.SessionID || page.TurnID != q.TurnID || len(page.Steps) > protocol.MaxTurnSteps {
		return empty, ErrUnavailable
	}
	for i := range page.Steps {
		s := &page.Steps[i]
		if s.Type == "tool" && s.Summary != "" {
			// The only supported target hint is a single file name. A
			// sensitive name must not hide the tool's observed status.
			if (s.Tool != "read" && s.Tool != "write" && s.Tool != "edit") ||
				strings.Contains(s.Summary, "/") || !workdiff.SafePath(s.Summary) {
				s.Summary = ""
			}
		}
	}
	page.Steps = stepdetail.Bound(page.Steps)
	if !page.Valid() {
		return empty, ErrUnavailable
	}
	return *page, nil
}

func (c *Client) Context(ctx context.Context, q protocol.ContextRead) (protocol.SessionContext, error) {
	var empty protocol.SessionContext
	if !c.ReadContext || !q.Valid() || !c.allowed(q.SessionID) {
		return empty, ErrUnavailable
	}
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return empty, err
	}
	s := r.Data.Context
	if s == nil || s.SessionID != q.SessionID || !s.Valid() {
		return empty, ErrUnavailable
	}
	return *s, nil
}

// A workspace binding is for the local Link only. It is never serialized
// into a phone response. A missing paths list means no observed turn.
type workspaceBinding struct {
	Repository         string   `json:"repository"`
	RepositoryIdentity string   `json:"repository_identity"`
	SessionID          string   `json:"session_id"`
	Project            string   `json:"project"`
	Root               string   `json:"root"`
	Identity           string   `json:"identity"`
	TurnID             string   `json:"turn_id"`
	Paths              []string `json:"paths"`
}

func (c *Client) workspace(ctx context.Context, q protocol.ChangesRead) (*workspaceBinding, error) {
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return nil, err
	}
	b := r.Data.Workspace
	if b == nil || b.SessionID != q.SessionID || b.TurnID != q.TurnID ||
		(b.Paths != nil) != (q.Scope == "turn") || len(b.Paths) > 512 || uuid.Validate(b.Project) != nil ||
		!filepath.IsAbs(b.Root) || filepath.Clean(b.Root) != b.Root {
		return nil, ErrUnavailable
	}
	st, err := os.Lstat(b.Root)
	if err != nil || !st.IsDir() {
		return nil, ErrUnavailable
	}
	if id, ok := fsutil.IdentityAt(b.Root, st); !ok || id.ID() != b.Identity {
		return nil, ErrUnavailable
	}
	if (b.Repository != "" || b.RepositoryIdentity != "") && (!directoryMatches(b.Repository, b.RepositoryIdentity) || worktree.Linked(ctx, b.Repository, b.Root) != nil) {
		return nil, ErrUnavailable
	}
	return b, nil
}

func (c *Client) Changes(ctx context.Context, q protocol.ChangesRead) (protocol.SessionChanges, error) {
	var empty protocol.SessionChanges
	if !c.ReadChanges || c.sessionID != "projects" || !q.Valid() || !c.allowed(q.SessionID) {
		return empty, ErrUnavailable
	}
	b, err := c.workspace(ctx, q)
	if err != nil {
		return empty, err
	}
	page, err := workdiff.Read(ctx, b.Root, q, b.Paths)
	if err != nil || !q.Matches(page) || !page.Valid() {
		return empty, ErrUnavailable
	}
	// A project can move or a new user turn can start while Git is running.
	after, err := c.workspace(ctx, q)
	if err != nil || after.Project != b.Project || after.Root != b.Root ||
		after.Identity != b.Identity || after.Repository != b.Repository || after.RepositoryIdentity != b.RepositoryIdentity || !slices.Equal(after.Paths, b.Paths) {
		return empty, ErrUnavailable
	}
	return page, nil
}
