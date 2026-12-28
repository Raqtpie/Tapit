package cc

// The CLI path is an opt-in, separate from the Desktop session registry.
// A client can name a published project and model, never a process, path,
// profile, --resume argument or arbitrary CLI flag.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/google/uuid"
	"tapit/protocol/session"
)

type picker struct {
	choices []session.Model
	at      time.Time
	loading chan struct{}
}
type cliPool struct {
	registration os.FileInfo
	saved        map[string]session.Info
	running      map[string]*cliRun
	offers       map[string]*picker
}

func (b *bridge) cliTargets(ctx context.Context, q session.List) []session.Project {
	var out []session.Project
	if !q.IncludeOrigins {
		return nil
	}
	for _, base := range b.cfg.Projects {
		p, ok := b.cliProject(cliProjectPrefix + base.ID)
		if !ok || q.Project != "" && q.Project != p.ID {
			continue
		}
		view := session.Project{ID: p.ID, Origin: "cli", Name: filepath.Base(p.Path) + " · CLI", CanCreate: b.cliValid(p)}
		// A background list or a second page must never launch Claude.
		if view.CanCreate && q.Project == p.ID && q.IncludeStartModels && q.Offset == 0 {
			view.StartModels = b.catalog(ctx, p, false)
		}
		out = append(out, view)
	}
	return out
}
func (b *bridge) catalog(ctx context.Context, p project, fresh bool) []session.Model {
	b.mu.Lock()
	c := b.cli.offers[p.ID]
	if c == nil {
		c = &picker{}
		b.cli.offers[p.ID] = c
	}
	if done := c.loading; done != nil {
		b.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		return slices.Clone(c.choices)
	}
	if !fresh && time.Since(c.at) < time.Minute {
		choices := slices.Clone(c.choices)
		b.mu.Unlock()
		return choices
	}
	c.loading = make(chan struct{})
	b.mu.Unlock()
	var choices []session.Model
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	r, err := b.launch(ctx, p, session.Info{ID: "cli_" + uuid.NewString(), Project: p.ID}, true, false)
	if err == nil {
		select {
		case choices = <-r.catalog:
		case <-r.done:
		case <-ctx.Done():
		}
		r.cancel()
	}
	b.mu.Lock()
	c.choices = choices
	c.at = time.Now()
	if len(choices) == 0 {
		c.at = c.at.Add(-55 * time.Second)
	}
	close(c.loading)
	c.loading = nil
	b.mu.Unlock()
	return slices.Clone(choices)
}

func (b *bridge) startCLI(ctx context.Context, q session.Start) (session.Info, error) {
	bad := session.Info{}
	p, ok := b.cliProject(q.Project)
	if !ok || len(q.Text) > 16384 || !b.cliValid(p) {
		return bad, errInactive
	}
	ctx, stop := context.WithTimeout(ctx, 17*time.Second)
	defer stop()
	// Never validate a requested model against a picker that includes it simply
	// because it was placed on the command line.
	if q.Model != "" && !offered(b.catalog(ctx, p, true), q.Model, q.Effort) {
		return bad, errInactive
	}
	info := session.Info{ID: "cli_" + uuid.NewString(), Project: p.ID, Model: q.Model, Effort: q.Effort}
	if !b.cfg.Redact {
		info.Title = session.FirstTitle(q.Text)
	}
	r, err := b.launch(ctx, p, info, false, false)
	if err != nil {
		return bad, err
	}
	sent := false
	defer func() {
		if !sent {
			r.cancel()
		}
	}()
	if !b.readyCLI(ctx, info.ID, r, info) || !b.cliValid(p) || ctx.Err() != nil {
		return bad, errInactive
	}
	// Commit the ID before dispatch. We never retry an ambiguous write, create
	// a second session, or fall back to a Desktop parent.
	b.mu.Lock()
	if b.stopped || b.cli.running[info.ID] != r || !b.isCLIBound(info.ID) || b.remember(info) != nil {
		b.mu.Unlock()
		return bad, errInactive
	}
	b.mu.Unlock()
	body := map[string]any{"type": "user", "session_id": r.spec.Session, "parent_tool_use_id": nil, "message": map[string]string{"role": "user", "content": q.Text}}
	encoded, err := json.Marshal(body)
	if err != nil {
		return bad, errInactive
	}
	// A partial stream-json line cannot constitute a message. Close the
	// failed worker, and never retry an ambiguous dispatch on a new ID.
	n, err := r.writeInput(ctx, append(encoded, '\n'))
	if n != len(encoded)+1 {
		_ = os.Remove(filepath.Join(filepath.Dir(b.cfg.Socket), cliStateDir, info.ID))
		return bad, errInactive
	}
	sent = true
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped || b.cli.running[info.ID] != r || !b.isCLIBound(info.ID) {
		return bad, errInactive
	}
	b.created[info.ID] = p.ID
	b.insert(info)
	return b.index[info.ID], err
}
func (b *bridge) wakeCLI(ctx context.Context, id string, requested bool) bool {
	b.mu.Lock()
	info, ok := b.cli.saved[id]
	p, found := b.cliProject(info.Project)
	created := b.created[id] == info.Project
	active := b.live(id) != nil
	r := b.cli.running[id]
	b.mu.Unlock()
	if !found || !ok || !created || !b.cliValid(p) {
		return false
	}
	if active {
		return true
	}
	if !requested {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	info.Model, info.Effort = "", ""
	newWorker := r == nil
	if newWorker {
		var err error
		r, err = b.launch(ctx, p, info, false, true)
		if err != nil {
			return false
		}
	}
	ready := b.readyCLI(ctx, id, r, info)
	if !ready && newWorker {
		r.cancel()
	}
	return ready
}
