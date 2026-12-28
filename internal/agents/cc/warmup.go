package cc

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

// KeepListening owns only the local socket. A pending Desktop tool must
// be able to reconnect after a daemon restart even with zero phones online.
// Neither catalogs nor model processes are started by this watcher.
func (a *Adapter) KeepListening(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var prior os.FileInfo
		path := filepath.Join(a.root(), "enabled")
		tick := time.NewTicker(750 * time.Millisecond)
		defer tick.Stop()
		for {
			st, err := os.Lstat(path)
			if err == nil && st.Mode().IsRegular() {
				if prior == nil || !os.SameFile(st, prior) || st.ModTime() != prior.ModTime() {
					if _, e := a.Open(ctx); e == nil {
						prior = st
					}
				}
			} else if prior != nil {
				a.Shutdown()
				prior = nil
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
	return func() { cancel(); <-done; a.Shutdown() }
}

type initialIndex struct {
	ready    chan struct{}
	deadline time.Time
}

func (b *bridge) signalIndex() {
	if b.initial.ready != nil {
		close(b.initial.ready)
		b.initial.ready = nil
	}
}

// A phone can reconnect before any Mod's first poll. Give registered
// projects one bounded startup window, never a per-refresh delay.
func (b *bridge) awaitIndex(ctx context.Context) {
	b.mu.Lock()
	initial := b.initial
	b.mu.Unlock()
	remaining := time.Until(initial.deadline)
	if initial.ready == nil || remaining <= 0 {
		return
	}
	t := time.NewTimer(remaining)
	defer t.Stop()
	select {
	case <-initial.ready:
	case <-t.C:
	case <-ctx.Done():
	}
}
