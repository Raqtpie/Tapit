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
	ID, Project                     string
	Archive, Delete, Rename         bool
	ConfirmedDelete, DeleteReadback bool
	seen                            time.Time
}
type managementReceipt struct{ ID, Project, Action, Title string }

// Desktop can keep its native confirmation open long after the phone RPC.
// Retain only a receipt matcher, never a dispatch or permission slot. Bound
// the hold in case Desktop exits without sending a final acknowledgement.
type pendingDeletion struct {
	job   *command
	until time.Time
}

func (b *bridge) waitForDelete(j *command) {
	if b.pendingDeletes == nil {
		b.pendingDeletes = make(map[string]pendingDeletion)
	}
	b.pruneDeletes()
	b.pendingDeletes[j.Management.SessionID] = pendingDeletion{job: j, until: time.Now().Add(15 * time.Minute)}
}

func (b *bridge) pruneDeletes() {
	now := time.Now()
	for id, pending := range b.pendingDeletes {
		if !now.Before(pending.until) {
			delete(b.pendingDeletes, id)
		}
	}
}

func (b *bridge) settlePendingDelete(e *engine, v event) bool {
	for id, pending := range b.pendingDeletes {
		j := pending.job
		if v.Key != j.Key || v.ID != j.ID || v.SID != j.SID || v.Project != j.management.parent.project ||
			!time.Now().Before(pending.until) || e != nil && (e.sid != v.SID || e.project != v.Project || e.startEpoch != j.management.parent.epoch) {
			continue
		}
		// A blocked Mod stops polling and can age out of the engine cache.
		// In that case let the next catalog, not the late ACK, update rows.
		if v.OK {
			if !matchesManagement(j, v) {
				return false
			}
			if e != nil {
				b.finishManagement(j, v)
			}
		}
		delete(b.pendingDeletes, id)
		return true
	}
	return false
}

type managementBinding struct {
	parent               parentOffer
	sourceDir, targetDir string
	target               *engine
	epoch                string
	deadline             time.Time
	done                 <-chan struct{}
	armed                bool
	confirmed            bool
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
		// During rolling upgrades only a Mod that checks the native
		// delete schema and verifies the caller separately can delete.
		o.Delete = o.Delete && o.ConfirmedDelete && o.DeleteReadback
		if o.ID == v.ID {
			o.Archive, o.Delete = false, false
		}
		if !localID.MatchString(o.ID) || (!o.Archive && !o.Delete && !o.Rename) || o.Project == "" ||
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

// Only renaming can use the target's own idle engine. Archiving and
// deleting still require an independent engine for the catalog readback.
func (b *bridge) canManage(id string, e *engine, target, project string, job *command) bool {
	if !localID.MatchString(id) || !localID.MatchString(target) || project == "" ||
		b.index[target].Project != project || b.dormant[target] != "" || b.desktopCheckout(target) ||
		time.Now().Before(b.pendingDeletes[target].until) ||
		b.managing[target] != job || id != target && b.managing[id] != nil || !managementIdle(e) || e.job != job ||
		b.live(id) != e || time.Since(e.seen) > modeTTL {
		return false
	}
	o := e.management[target]
	if o.Project != project || time.Since(o.seen) > 15*time.Second {
		return false
	}
	if id == target {
		return o.Rename && (job == nil || job.Management != nil && job.Management.Action == "rename")
	}
	if t := b.engines[target]; t != nil && (t.job != nil || t.preparingReview || t.exiting() || t.ask != nil && t.ask.open() ||
		b.live(target) != nil && !managementIdle(t)) {
		return false
	}
	return true
}

func (b *bridge) managementChoices(target, project string) (archive, remove, rename bool) {
	for id, e := range b.engines {
		o, ok := e.management[target]
		if ok && b.canManage(id, e, target, project, nil) {
			archive = archive || o.Archive
			remove = remove || o.Delete
			rename = rename || o.Rename
			if archive && remove && rename {
				break
			}
		}
	}
	return
}

func (o managementOffer) allows(action string) bool {
	return action == "archive" && o.Archive || action == "delete" && o.Delete || action == "rename" && o.Rename
}

func (b *bridge) reserveManagement(ctx context.Context, c *command) bool {
	q := c.Management
	if q == nil || !q.Valid() || ctx.Err() != nil {
		return false
	}
	var source *engine
	for id, e := range b.engines {
		if id == q.SessionID && q.Action != "rename" {
			continue
		}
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
	return j.management != nil && !j.management.armed && b.validManagement(e, j)
}

func (b *bridge) validManagement(e *engine, j *command) bool {
	s, q := j.management, j.Management
	if s == nil || q == nil || !q.Valid() || time.Now().After(s.deadline) || s.parent.epoch != e.startEpoch ||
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
	return q != nil && m != nil && v.Key == j.Key && q.Project == m.Project && q.SessionID == m.ID && q.Action == m.Action && q.Title == m.Title
}

func (b *bridge) armManagement(e *engine, v event) any {
	j := e.job
	if j == nil || !j.taken || !matchesManagement(j, v) || !b.currentManagement(e, j) {
		return nil
	}
	j.management.armed = true
	return map[string]bool{"armed": true}
}

// The native permission prompt may arrive after a timeout or a rebind.
// Resolve it at most once, only for the original confirmed delete job.
func (b *bridge) confirmDeletion(e *engine, v event) any {
	j := e.job
	if j == nil || !j.taken || !matchesManagement(j, v) || j.Management.Action != "delete" ||
		!j.Management.Confirmed || !nativeCallID.MatchString(v.Call) || j.management == nil ||
		!j.management.armed || j.management.confirmed || !b.validManagement(e, j) {
		return nil
	}
	j.management.confirmed = true
	return map[string]bool{"confirmed": true}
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
		if e != j.management.target || e.startEpoch != j.management.epoch || e.job != nil && (e.job != j || j.Management.Action != "rename") ||
			e.preparingReview || e.exiting() || e.ask != nil && e.ask.open() || b.live(id) != nil && !managementIdle(e) {
			return false
		}
	}
	if j.Management.Action == "rename" {
		row, ok := b.index[id]
		if !ok {
			return false
		}
		if !b.cfg.Redact {
			row.Title = j.Management.Title
		}
		b.index[id] = row
		b.indexed = time.Time{}
		return true
	}
	if e := b.engines[id]; e != nil {
		e.clear()
		delete(b.engines, id)
	}
	for _, e := range b.engines {
		delete(e.management, id)
	}
	delete(b.index, id)
	delete(b.nested, id)
	for child, link := range b.nested {
		if link.parent == id {
			delete(b.nested, child)
		}
	}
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
