package codex

import (
	"context"
	"sync"
)

// A thread can be closed and rebound while its RPC is in flight. Key the
// operation lock by native ID rather than the replaceable *state. References
// include waiters so there is never a second lock for an ID in use.
type sessionLocks struct {
	mu   sync.Mutex
	byID map[string]*sessionLock
}

type sessionLock struct {
	held  chan struct{}
	users int
}

func (l *sessionLocks) acquire(ctx context.Context, id string) (func(), error) {
	if id == "" || ctx.Err() != nil {
		return nil, errUnavailable
	}
	l.mu.Lock()
	if l.byID == nil {
		l.byID = make(map[string]*sessionLock)
	}
	slot := l.byID[id]
	if slot == nil {
		slot = &sessionLock{held: make(chan struct{}, 1)}
		l.byID[id] = slot
	}
	slot.users++
	l.mu.Unlock()

	drop := func() {
		l.mu.Lock()
		slot.users--
		if slot.users == 0 {
			delete(l.byID, id)
		}
		l.mu.Unlock()
	}
	select {
	case slot.held <- struct{}{}:
		unlock := func() { <-slot.held; drop() }
		if ctx.Err() != nil {
			unlock()
			return nil, errUnavailable
		}
		return unlock, nil
	case <-ctx.Done():
		drop()
		return nil, errUnavailable
	}
}
