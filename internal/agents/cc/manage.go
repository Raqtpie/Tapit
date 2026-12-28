package cc

import (
	"context"
	"slices"
	"time"

	"tapit/protocol/session"
)

// These reports are short-lived, per-source tool checks, never properties
// of a cached Desktop row. The Mod rechecks the exact input at dispatch.
type managementReport struct {
	Reset  bool
	Offers []managementOffer
}
type managementOffer struct {
	ID, Project     string
	Archive, Delete bool
	seen            time.Time
}
type managementReceipt struct{ ID, Project, Action string }
type managementBinding struct {
	parent               parentOffer
	sourceDir, targetDir string
	target               *engine
	epoch                string
	deadline             time.Time
	done                 <-chan struct{}
	armed                bool
}

func (b *bridge) observeManagement(e *engine, v event) {
	if v.Management == nil || isCLI(v.ID) || len(v.Management.Offers) > 8 {
		e.management = nil
		return
	}
	if v.Management.Reset {
		e.management = nil
	}
	now := time.Now()
	for _, o := range v.Management.Offers {
		delete(e.management, o.ID)
		if o.ID == v.ID || !localID.MatchString(o.ID) || (!o.Archive && !o.Delete) || o.Project == "" ||
			b.index[o.ID].Project != o.Project || b.desktopCheckout(o.ID) {
			continue
		}
		if e.management == nil {
			e.management = make(map[string]managementOffer)
		}
		if len(e.management) < maxDesktopRows {
			o.seen = now
			e.management[o.ID] = o
		}
	}
}

func managementIdle(e *engine) bool {
	return e != nil && e.current.State != "running" && !e.exiting() && !e.preparingReview &&
		!e.hasQuestion() && (e.ask == nil || !e.ask.open())
}

// Caller holds b.mu. The target may be asleep, but the operation must come
// from a distinct idle Desktop engine. Never wake or repurpose the target.
func (b *bridge) canManage(id string, e *engine, target, project string, job *command) bool {
	if id == target || !localID.MatchString(id) || !localID.MatchString(target) || project == "" ||
		b.index[target].Project != project || b.dormant[target] != "" || b.desktopCheckout(target) ||
		b.managing[target] != job || b.managing[id] != nil || !managementIdle(e) || e.job != job ||
		b.live(id) != e || time.Since(e.seen) > modeTTL {
		return false
	}
	o := e.management[target]
	if o.Project != project || time.Since(o.seen) > 15*time.Second {
		return false
	}
	if t := b.engines[target]; t != nil && (t.job != nil || t.preparingReview || t.exiting() || t.ask != nil && t.ask.open() ||
		b.live(target) != nil && !managementIdle(t)) {
		return false
	}
	return true
}

func (b *bridge) managementChoices(target, project string) (archive, remove bool) {
	for id, e := range b.engines {
		o, ok := e.management[target]
		if ok && b.canManage(id, e, target, project, nil) {
			archive = archive || o.Archive
			remove = remove || o.Delete
			if archive && remove {
				break
			}
		}
	}
	return
}

func (o managementOffer) allows(action string) bool {
	return action == "archive" && o.Archive || action == "delete" && o.Delete
}

func (b *bridge) reserveManagement(ctx context.Context, c *command) bool {
	q := c.Management
	if q == nil || !q.Valid() || ctx.Err() != nil {
		return false
	}
	var source *engine
	for id, e := range b.engines {
		if !e.management[q.SessionID].allows(q.Action) || !b.canManage(id, e, q.SessionID, q.Project, nil) {
			continue
		}
		if source == nil || (e.project == q.Project && source.project != q.Project) ||
			(e.project == q.Project) == (source.project == q.Project) && id < c.ID {
			source = e
			c.ID = id
		}
	}
	if source == nil {
		return false
	}
	s := &managementBinding{parent: source.parentOffer(c.ID), target: b.engines[q.SessionID], done: ctx.Done(), deadline: time.Now().Add(commandTimeout)}
	if s.target != nil {
		s.epoch = s.target.startEpoch
	}
	s.sourceDir, s.targetDir = b.startRoots(s.parent, q.Project)
	if s.sourceDir == "" || s.targetDir == "" {
		return false
	}
	c.management = s
	return true
}

func (b *bridge) currentManagement(e *engine, j *command) bool {
	s, q := j.management, j.Management
	if s == nil || q == nil || !q.Valid() || s.armed || time.Now().After(s.deadline) || s.parent.epoch != e.startEpoch ||
		e.sid != j.SID || !b.canManage(j.ID, e, q.SessionID, q.Project, j) || !e.management[q.SessionID].allows(q.Action) ||
		b.engines[q.SessionID] != s.target || s.target != nil && s.epoch != s.target.startEpoch {
		return false
	}
	source, target := b.startRoots(s.parent, q.Project)
	select {
	case <-s.done:
		return false
	default:
	}
	return s.sourceDir == source && s.targetDir == target
}

func matchesManagement(j *command, v event) bool {
	q, m := j.Management, v.Managed
	return q != nil && m != nil && v.Key == j.Key && q.Project == m.Project && q.SessionID == m.ID && q.Action == m.Action
}

func (b *bridge) armManagement(e *engine, v event) any {
	j := e.job
	if j == nil || !j.taken || !matchesManagement(j, v) || !b.currentManagement(e, j) {
		return nil
	}
	j.management.armed = true
	return map[string]bool{"armed": true}
}

// Only a matching readback of the native change can retire a catalog row.
// No transcript, host settings, CLI records or workspace files are edited.
func (b *bridge) finishManagement(j *command, v event) bool {
	if !matchesManagement(j, v) || !j.management.armed {
		return false
	}
	id := j.Management.SessionID
	if next := b.index[id].Project; next != "" && next != j.Management.Project {
		return false
	}
	if e := b.engines[id]; e != nil {
		if e != j.management.target || e.startEpoch != j.management.epoch || e.job != nil ||
			e.preparingReview || e.exiting() || e.ask != nil && e.ask.open() || b.live(id) != nil && !managementIdle(e) {
			return false
		}
		e.clear()
		delete(b.engines, id)
	}
	for _, e := range b.engines {
		delete(e.management, id)
	}
	delete(b.index, id)
	delete(b.opening, id)
	delete(b.dormant, id)
	b.order = slices.DeleteFunc(b.order, func(k string) bool { return k == id })
	// Ignore a stale heartbeat or a pre-mutation sidebar refresh already
	// in flight. A later Desktop unarchive may publish the same ID again.
	if b.recentlyManaged == nil {
		b.recentlyManaged = make(map[string]time.Time)
	}
	for k, until := range b.recentlyManaged {
		if time.Now().After(until) {
			delete(b.recentlyManaged, k)
		}
	}
	b.recentlyManaged[id] = time.Now().Add(engineTTL)
	b.indexed = time.Time{}
	return true
}

func (b *bridge) Manage(ctx context.Context, q session.Manage) error {
	if !q.Valid() || !q.Confirmed || !localID.MatchString(q.SessionID) {
		return errInactive
	}
	_, err := b.call(ctx, "", command{Op: "manage", Management: &q})
	return err
}
