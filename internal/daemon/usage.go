package daemon

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"tapit/internal/agents"
	"tapit/protocol/device"
)

const (
	usageRefresh = time.Minute
	usageTimeout = 4 * time.Second
	usageGrace   = 30 * time.Millisecond
)

type usageRuntime interface {
	agents.UsageProvider
	Close() error
}

// All phones share one in-flight read per adapter. Reuse the result, including
// an unavailable observation, only while the same runtime remains connected.
type usageCache struct {
	mu     sync.Mutex
	latest map[string]*usageRead
}

type usageRead struct {
	generation string
	started    time.Time
	previous   *device.Usage
	done       chan struct{}
	// Closing done publishes the fields below.
	canceled bool
	value    *device.Usage
}

func (r *usageRead) ready() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

// Only the current hello and its optional worker retain the opened runtime.
// Both can check its generation until they release it. The cache stores just
// the observation and opaque generation, never the runtime.
type usageLease struct {
	*usageRead
	source  usageRuntime
	holders atomic.Int32
}

func (l *usageLease) release() {
	if l.holders.Add(-1) == 0 {
		l.source.Close()
	}
}

func (l *usageLease) currentGeneration() string {
	if s, ok := l.source.(agents.UsageSource); ok {
		return s.UsageSource()
	}
	return ""
}

// read takes ownership of the runtime returned by Open. The connection
// context outlives an individual hello, but cancels the read on disconnect.
func (c *usageCache) read(ctx context.Context, name string, source usageRuntime) *usageLease {
	lease := &usageLease{source: source}
	generation := lease.currentGeneration()
	now := time.Now()
	var previous *device.Usage
	c.mu.Lock()
	if prev := c.latest[name]; prev != nil {
		same := generation != "" && generation == prev.generation
		age := now.Sub(prev.started)
		if !prev.ready() || same && !prev.canceled && age < usageRefresh {
			c.mu.Unlock()
			if same {
				lease.usageRead = prev
				lease.holders.Store(1)
				return lease
			}
			source.Close()
			return nil // A different runtime is still finishing its read.
		}
		if same && age < 2*usageRefresh {
			previous = prev.value
		}
	}
	if c.latest == nil {
		c.latest = make(map[string]*usageRead)
	}
	next := &usageRead{generation: generation, started: now, previous: previous, done: make(chan struct{})}
	c.latest[name] = next
	c.mu.Unlock()
	lease.usageRead = next
	lease.holders.Store(2)
	go func() {
		defer close(next.done)
		defer lease.release()
		request, cancel := context.WithTimeout(ctx, usageTimeout)
		defer cancel()
		value := source.Usage(request)
		next.canceled = ctx.Err() != nil || lease.currentGeneration() != generation
		if !next.canceled && request.Err() == nil && value.ValidFor(name) {
			next.value = value.Current(time.Now().Unix())
		}
	}()
	return lease
}

type usageReads map[int]*usageLease

// Give fast, local observations one shared budget. A slow provider can fill
// the cache for a later hello without holding up sessions or other agents.
func (reads usageReads) apply(ctx context.Context, rows []device.Agent) {
	if len(reads) == 0 {
		return
	}
	wait, cancel := context.WithTimeout(ctx, usageGrace)
	defer cancel()
	for _, r := range reads {
		if r != nil {
			select {
			case <-r.done:
			case <-wait.Done():
			}
		}
	}
	now := time.Now()
	for i, r := range reads {
		if r == nil {
			continue
		}
		defer r.release()
		// The user may have switched accounts while waiting on another agent.
		if r.currentGeneration() != r.generation {
			continue
		}
		if r.ready() {
			rows[i].Usage = r.value.Current(now.Unix())
		} else if now.Sub(r.started) < usageTimeout {
			// Keep a recent observation visible during a slow refresh only.
			rows[i].Usage = r.previous.Current(now.Unix())
		}
	}
}
