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

// A newly bound engine can report itself before list_sessions reports its
// parent. Share one short read barrier between phones, only when another
// connected Mod can verify the relationship. Never classify by title.
type catalogCheck struct {
	initialIndex
	ids map[string]bool
}

func (b *bridge) recheckRoot(id string) {
	if b.live(id) == nil {
		return
	}
	for key, peer := range b.engines {
		if key == id || !peer.sideCatalog || !peer.childCatalog || b.live(key) == nil {
			continue
		}
		check := &b.rootCheck
		if check.ready == nil || time.Until(check.deadline) <= 0 {
			*check = catalogCheck{
				initialIndex: initialIndex{ready: make(chan struct{}), deadline: time.Now().Add(900 * time.Millisecond)},
				ids:          make(map[string]bool),
			}
		}
		check.ids[id] = true
		peer.refreshIndex = true
		return
	}
}

func (b *bridge) observeRoots(v event) {
	check := &b.rootCheck
	if check.ready == nil {
		return
	}
	// A separate listing can confirm either attachment or detachment.
	// Self can only resolve an ambiguous link with positive evidence.
	if v.SideChats != nil && v.ChildChats != nil {
		for _, row := range v.Rows[1:] {
			delete(check.ids, row.ID)
		}
	}
	if b.nested[v.ID].parent != "" {
		delete(check.ids, v.ID)
	}
	if len(check.ids) == 0 || time.Until(check.deadline) <= 0 {
		close(check.ready)
		*check = catalogCheck{}
	}
}

func (b *bridge) signalIndex() {
	if b.initial.ready != nil {
		close(b.initial.ready)
		b.initial.ready = nil
	}
}

// A phone can reconnect before any Mod's first poll or catch a newly
// bound chat between reports. Readers share the original deadline.
func (b *bridge) awaitIndex(ctx context.Context) {
	b.mu.Lock()
	initial := b.initial
	if initial.ready == nil {
		initial = b.rootCheck.initialIndex
	}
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
