package cc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"tapit/internal/agents"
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
	source desktopHint
	// Only new drafts have a creation target. History recovery always uses
	// the exact selected session, never the last catalog publisher.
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
	f := b.recovery.flight
	if (f != nil && f.target == "") || !b.desktopDormant() {
		return false
	}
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

// Only an entirely dormant Desktop can need a blank Code page. A sleeping
// target alongside a live session gets only its own direct navigation.
func (b *bridge) desktopDormant() bool {
	for id, e := range b.engines {
		if !isCLI(id) && (b.live(id) != nil || e.job != nil || e.ask != nil && e.ask.open() || e.hasQuestion()) {
			return false
		}
	}
	return true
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

// Reserve one attempt before consulting LaunchServices. Only an explicit,
// claimed draft request can reach this path. Never hold the bridge lock
// while waiting on another process.
func (b *bridge) prepareWith(ctx context.Context, projectID string, nav desktopNavigation) error {
	b.mu.Lock()
	p, ok := b.creationTarget(projectID)
	if !ok || ctx.Err() != nil || b.stopped || !b.cfg.Create || !b.cfg.UserPlugin {
		b.mu.Unlock()
		return errInactive
	}
	if b.creationHost(projectID) != "" {
		b.mu.Unlock()
		return nil
	}
	if !b.canPrepareStart(projectID) {
		b.mu.Unlock()
		return errInactive
	}
	if b.recovery.flight != nil {
		b.mu.Unlock()
		return nil
	}
	dir := hintIdentity(p)
	if dir == "" {
		b.mu.Unlock()
		return errInactive
	}
	// The daemon cancels each request after replying. The bridge owns
	// the short, cancellable navigation after that point.
	life, cancel := context.WithTimeout(context.Background(), 24*time.Second)
	f := &desktopWake{source: b.recovery.source, target: projectID, identity: dir, started: time.Now(), cancel: cancel}
	b.recovery.flight = f
	b.mu.Unlock()

	instance := nav.instance(ctx)
	if instance == "" || ctx.Err() != nil {
		b.finishDesktopRecovery(f)
		return agents.ErrDesktopOffline
	}
	go b.restoreDesktop(life, f, nav, instance)
	return nil
}

func (b *bridge) finishDesktopRecovery(f *desktopWake) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.recovery.flight == f {
		b.stopDesktopRecovery()
	}
}

func (b *bridge) restoreDesktop(ctx context.Context, f *desktopWake, nav desktopNavigation, instance string) {
	defer b.finishDesktopRecovery(f)
	resume := desktopSessionPrefix + f.source.ID
	// Warm Desktop usually binds on the first link. A freshly started
	// Desktop can show only history. In that case initialize Code with a
	// blank page and return to exactly the same ID. Do not supply a folder
	// or prompt: Desktop can ask for extra trust on a folder-bearing link.
	for step, pause := range []time.Duration{0, 4 * time.Second, 10 * time.Second} {
		if step == 0 && f.target == "" {
			continue // the explicit History request already delivered this link
		}
		if pause > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
		}
		if nav.instance(ctx) != instance || !b.validRecovery(ctx, f) {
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
	if ctx.Err() != nil || b.recovery.flight != f || b.stopped {
		return false
	}
	if f.target == "" {
		return b.desktopDormant() && b.historyCurrent(ctx, f)
	}
	if !b.canPrepareStart(f.target) {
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
	if !b.registrationCurrent() {
		return false
	}
	b.opening[f.source.ID] = f.started
	return true
}

func (b *bridge) registrationCurrent() bool {
	root, err := os.OpenRoot(filepath.Dir(b.cfg.Socket))
	if err != nil {
		return false
	}
	defer root.Close()
	return b.pendingEnabled(root)
}
