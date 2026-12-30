package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const desktopSessionPrefix = "claude://claude.ai/epitaxy/"

// Protected by bridge.mu. A recovery is navigation only. In particular, it
// has no user text, model, command, decision or permission to create a chat.
type desktopRecovery struct {
	raw    []byte
	source desktopHint
	flight *desktopWake
}

type desktopWake struct {
	source   desktopHint
	target   string
	identity string
	started  time.Time
	cancel   context.CancelFunc
}

// A cold list may advertise an opening action, never creation authority.
// Prefer the explicitly registered entry. Without one, use only the last
// Desktop Mod that supplied the index (the first row), never a list search.
func (b *bridge) recoverySource() desktopHint {
	r := &b.recovery
	if r.source.ID != "" && bytes.Equal(r.raw, b.lastHints) {
		return r.source
	}
	r.raw, r.source = b.lastHints, desktopHint{}
	if len(r.raw) == 0 {
		if len(b.cfg.Projects) > 0 && localID.MatchString(b.cfg.Entry) {
			// A fresh --session install may have no index yet. An existing
			// index rejected during restore must not look like a fresh install.
			if _, err := os.Lstat(filepath.Join(filepath.Dir(b.cfg.Socket), desktopHintsFile)); !os.IsNotExist(err) {
				return r.source
			}
			p := b.cfg.Projects[0]
			r.source = desktopHint{ID: b.cfg.Entry, Project: p.ID, Identity: hintIdentity(p)}
		}
		return r.source
	}
	var hints desktopHints
	if len(r.raw) > maxHintBytes || json.Unmarshal(r.raw, &hints) != nil || hints.Registration != filepath.Base(b.cfg.Socket) || len(hints.Rows) == 0 || len(hints.Rows) > maxDesktopRows {
		return r.source
	}
	if b.cfg.Entry == "" {
		r.source = hints.Rows[0]
	} else if len(b.cfg.Projects) > 0 {
		for _, row := range hints.Rows {
			if row.ID == b.cfg.Entry && row.Project == b.cfg.Projects[0].ID {
				r.source = row
				break
			}
		}
	}
	return r.source
}

// Called with b.mu held. Never route around a running or restricted Mod
// by opening a different session. A pending explicit history wake wins too.
func (b *bridge) canPrepareStart(projectID string) bool {
	owner, registered := b.cfg.owner()
	if checkDesktopHost() != nil || b.stopped || !b.cfg.Create || !b.cfg.UserPlugin ||
		!registered || !owner.Registered || !owner.Installed || projectID == "" || strings.HasPrefix(projectID, cliProjectPrefix) {
		return false
	}
	if _, ok := b.creationTarget(projectID); !ok {
		return false
	}
	for id, e := range b.engines {
		if !isCLI(id) && (b.live(id) != nil || e.job != nil || e.ask != nil && e.ask.open() || e.hasQuestion()) {
			return false
		}
	}
	f := b.recovery.flight
	for id, at := range b.opening {
		if !isCLI(id) && time.Since(at) < 30*time.Second && (f == nil || id != f.source.ID || at != f.started) {
			return false
		}
	}
	source := b.recoverySource()
	if source.AwaitingCheckout || b.discovered.checkouts[source.ID].awaiting {
		return false
	}
	if !localID.MatchString(source.ID) || source.Identity == "" || b.index[source.ID].Project != source.Project || f != nil && f.source != source {
		return false
	}
	p, ok := b.project(source.Project)
	return ok && source.Identity == hintIdentity(p)
}

func (b *bridge) stopDesktopRecovery() {
	if f := b.recovery.flight; f != nil {
		b.recovery.flight = nil
		f.cancel()
	}
}

type desktopNavigation struct {
	instance func(context.Context) string
	open     func(context.Context, string) error
}

// Only the authenticated, deduplicated new-draft action may call this. The
// request can return immediately. The phone reads real offers on later polls.
func (b *bridge) prepareStart(ctx context.Context, projectID string) bool {
	return b.prepareWith(ctx, projectID, desktopNavigation{desktopInstance, openDesktopURL})
}

func (b *bridge) prepareWith(ctx context.Context, projectID string, nav desktopNavigation) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil || b.stopped || !b.cfg.Create || !b.cfg.UserPlugin {
		return false
	}
	p, ok := b.creationTarget(projectID)
	if !ok {
		return false
	}
	if b.creationHost(projectID) != "" {
		return true
	}
	if !b.canPrepareStart(projectID) {
		return false
	}
	if b.recovery.flight != nil {
		return true
	}
	dir := hintIdentity(p)
	if dir == "" {
		return false
	}
	// The daemon cancels each request as soon as it writes the reply. Own
	// this short-lived operation on the bridge until shutdown or timeout.
	life, cancel := context.WithTimeout(context.Background(), 24*time.Second)
	f := &desktopWake{source: b.recovery.source, target: projectID, identity: dir, started: time.Now(), cancel: cancel}
	b.recovery.flight = f
	go b.restoreDesktop(life, f, nav)
	return true
}

func (b *bridge) restoreDesktop(ctx context.Context, f *desktopWake, nav desktopNavigation) {
	defer func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.recovery.flight == f {
			b.stopDesktopRecovery()
		}
	}()
	instance := nav.instance(ctx)
	if instance == "" {
		return
	}
	resume := desktopSessionPrefix + f.source.ID
	// Warm Desktop usually binds on the first link. A freshly started
	// Desktop can show only history. In that case initialize Code with a
	// blank page and return to exactly the same ID. Do not supply a folder
	// or prompt: Desktop can ask for extra trust on a folder-bearing link.
	for step, pause := range []time.Duration{0, 4 * time.Second, 10 * time.Second} {
		if pause > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
			if nav.instance(ctx) != instance {
				return
			}
		}
		if !b.validRecovery(ctx, f) {
			return
		}
		link := resume
		if step == 1 {
			link = "claude://code/new"
		}
		if nav.open(ctx, link) != nil {
			return
		}
	}
}

// Recheck directory identities and the original registration before each
// navigation. A new live Mod, removal or restart ends this attempt.
func (b *bridge) validRecovery(ctx context.Context, f *desktopWake) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil || b.recovery.flight != f || !b.canPrepareStart(f.target) {
		return false
	}
	source, ok := b.project(f.source.Project)
	target, known := b.creationTarget(f.target)
	if !ok || !known || hintIdentity(target) != f.identity {
		return false
	}
	dir := filepath.Dir(b.cfg.Socket)
	home := filepath.Dir(dir)
	if source.checkDir(home) != nil || target.checkDir(home) != nil {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	if !b.pendingEnabled(root) {
		return false
	}
	b.opening[f.source.ID] = f.started
	return true
}
