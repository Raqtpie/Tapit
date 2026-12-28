//go:build !windows

package cc

import (
	"fmt"
	"testing"
	"time"

	"tapit/protocol/session"
)

func TestBridgeCacheBoundsAndExpiry(t *testing.T) {
	f := newHistoryFixture(t)
	b := f.b
	b.opening = map[string]time.Time{otherID: time.Now().Add(-2 * cacheGrace)}
	b.engines[otherID] = &engine{project: f.v.Project, seen: time.Now().Add(-2 * cacheGrace)}
	for i := 0; i < maxDesktopIndex+3; i++ {
		b.insert(session.Info{ID: fmt.Sprintf("local_01020304-0506-4708-890a-%012x", i), Project: f.v.Project})
	}
	if len(b.index) != maxDesktopIndex || len(b.order) != maxDesktopIndex || b.live(chatID) == nil {
		t.Fatal("unbounded index or evicted live session")
	}
	b.replace([]session.Info{*f.v.Self, {ID: otherID, Project: f.v.Project}})
	if b.engines[otherID] != nil || len(b.opening) != 0 || b.index[otherID].ID != otherID {
		t.Fatal("expired engine must leave only the sidebar row")
	}
	offer := planExitOffer{tickets: map[string]string{}}
	previous := offer.ticket("first")
	for i := 0; i < maxPlanReaders; i++ {
		offer.ticket(fmt.Sprint(i))
	}
	if len(offer.tickets) != maxPlanReaders || offer.ticket("first") == previous {
		t.Fatal("stale reader ticket survived eviction")
	}
}
