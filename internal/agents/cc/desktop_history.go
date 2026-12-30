package cc

import (
	"context"
	"path/filepath"
	"time"

	"tapit/internal/agents"
)

// Allow an explicit retry after the UI's loading window. An unavailable
// application or failed first navigation must not consume this window.
const desktopHistoryWait = 20 * time.Second

func (b *bridge) wake(ctx context.Context, id string, requested bool) error {
	if isCLI(id) {
		if b.wakeCLI(ctx, id, requested) {
			return nil
		}
		return errInactive
	}
	return b.wakeDesktop(ctx, id, requested, desktopNavigation{desktopInstance, openDesktopURL})
}

// Called with b.mu held. Only a registered, indexed local destination may
// be navigated to. Neither a cached ID nor an open URL grants a history read.
func (b *bridge) historyHint(id string) desktopHint {
	v, ok := b.index[id]
	if !ok || v.ID != id || !localID.MatchString(id) || !b.accepts(v) || !b.hintAllowed(id, v.Project) {
		return desktopHint{}
	}
	p, ok := b.project(v.Project)
	if !ok || p.checkDir(filepath.Dir(filepath.Dir(b.cfg.Socket))) != nil {
		return desktopHint{}
	}
	owner := p
	if b.cfg.UserPlugin {
		owner, _ = b.cfg.owner()
	}
	if !owner.Registered || !owner.Installed {
		return desktopHint{}
	}
	identity := hintIdentity(p)
	if identity == "" {
		return desktopHint{}
	}
	return desktopHint{ID: id, Project: v.Project, Identity: identity, AwaitingCheckout: b.discovered.checkouts[id].awaiting}
}

// Reserve under the lock, but never run a LaunchServices query with it held.
// A nil request and nil error mean the engine is already bound.
func (b *bridge) reserveHistoryWake(ctx context.Context, id string, requested bool) (*desktopWake, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.live(id) != nil {
		return nil, nil
	}
	if !requested || ctx.Err() != nil || b.stopped {
		return nil, errInactive
	}
	hint := b.historyHint(id)
	if hint.ID == "" || !b.registrationCurrent() {
		return nil, errInactive
	}
	b.pruneOpenings()
	if time.Since(b.opening[id]) < desktopHistoryWait {
		return nil, agents.ErrDesktopWaking
	}
	if len(b.opening) >= maxDesktopIndex {
		return nil, errInactive
	}
	// A new selection supersedes a pending cold start. If the user returns
	// to that conversation, don't confuse a cancelled attempt with a live one.
	if old := b.recovery.flight; old != nil {
		if b.opening[old.source.ID] == old.started {
			delete(b.opening, old.source.ID)
		}
		b.stopDesktopRecovery()
	}
	f := &desktopWake{source: hint, started: time.Now()}
	b.opening[id] = f.started
	return f, nil
}

func (b *bridge) wakeDesktop(ctx context.Context, id string, requested bool, nav desktopNavigation) error {
	f, err := b.reserveHistoryWake(ctx, id, requested)
	if f == nil {
		return err
	}
	instance := nav.instance(ctx)
	err = b.openHistory(ctx, f, nav, instance)
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.live(id) != nil {
		return nil
	}
	if err != nil {
		if b.opening[id] == f.started {
			delete(b.opening, id)
		}
		return err
	}
	// Missing worktrees need Desktop to re-establish the original checkout.
	// Do not navigate to a blank page while it is waiting for that decision.
	if !f.source.AwaitingCheckout && b.recovery.flight == nil && b.desktopDormant() && b.historyCurrent(ctx, f) {
		life, cancel := context.WithDeadline(context.Background(), f.started.Add(desktopHistoryWait))
		f.cancel = cancel
		b.recovery.flight = f
		go b.restoreDesktop(life, f, nav, instance)
	}
	return agents.ErrDesktopWaking
}

func (b *bridge) openHistory(ctx context.Context, f *desktopWake, nav desktopNavigation, instance string) error {
	if instance == "" || nav.instance(ctx) != instance {
		return agents.ErrDesktopOffline
	}
	b.mu.Lock()
	valid := b.historyCurrent(ctx, f)
	b.mu.Unlock()
	if !valid {
		return errInactive
	}
	return nav.open(ctx, desktopSessionPrefix+f.source.ID)
}

func (b *bridge) historyCurrent(ctx context.Context, f *desktopWake) bool {
	hint, started := f.source, f.started
	if ctx.Err() != nil || b.stopped || b.opening[hint.ID] != started || b.live(hint.ID) != nil {
		return false
	}
	for id, at := range b.opening {
		if id != hint.ID && at.After(started) {
			return false
		}
	}
	return b.historyHint(hint.ID) == hint && b.registrationCurrent()
}
