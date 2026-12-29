package cc

import (
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

// Bound the cache by the existing private IPC byte budget. Even the
// smallest local session ID, project binding and JSON keys take >64 bytes.
// A refresh and the previous live bindings can coexist.
const (
	maxBridgeBody   = 2 << 20
	maxDesktopRows  = maxBridgeBody / 64
	maxDesktopIndex = 2 * maxDesktopRows
	cacheGrace      = 30 * time.Second
)

// Reclaim stale runtime payloads even if the session remains in the
// Desktop sidebar. A live callback, outstanding command or undispatched
// decision must never be evicted merely to fit a new engine.
func (b *bridge) pruneEngines(grace time.Duration) {
	b.pruneDeletes()
	now := time.Now()
	for id, e := range b.engines {
		b.pruneEngine(id, e, now, grace)
	}
}

func (b *bridge) pruneEngine(id string, e *engine, now time.Time, grace time.Duration) {
	if isCLI(id) || now.Sub(e.seen) <= grace || e.job != nil || e.history != nil ||
		e.preparingReview || e.exiting() || e.hasQuestion() ||
		e.ask != nil && (e.ask.deciding || e.ask.live() || e.ask.suspended ||
			e.ask.nativeBinding != "" && e.ask.choice == "" && !e.ask.delivered) {
		return
	}
	e.clear()
	delete(b.engines, id)
}

// Cached sidebar rows are hints. Preserve live bindings, persisted CLI
// rows and the explicit entry. A new host refresh restores evicted rows.
func (b *bridge) makeIndexRoom() bool {
	if len(b.index) < maxDesktopIndex+len(b.cli.saved) {
		return true
	}
	for i := len(b.order) - 1; i >= 0; i-- {
		id := b.order[i]
		if id == b.cfg.Entry || isCLI(id) || b.engines[id] != nil || b.dormant[id] != "" {
			continue
		}
		delete(b.index, id)
		delete(b.dormant, id)
		if !b.discovered.checkouts[id].pinned {
			delete(b.discovered.checkouts, id)
		}
		b.order = slices.Delete(b.order, i, i+1)
		return true
	}
	return false
}

func (b *bridge) pruneOpenings() {
	now := time.Now()
	for id, at := range b.opening {
		if now.Sub(at) >= cacheGrace {
			delete(b.opening, id)
		}
	}
}

func (b *bridge) project(id string) (project, bool) {
	for _, p := range b.cfg.Projects {
		if id == p.ID {
			return p, true
		}
	}
	return b.discovered.project(id)
}
func (b *bridge) accepts(v session.Info) bool {
	if until, ok := b.recentlyManaged[v.ID]; ok && time.Now().Before(until) {
		return false
	}
	if isCLI(v.ID) {
		entry, ok := b.cli.saved[v.ID]
		return ok && entry.Project == v.Project
	}
	if _, ok := b.project(v.Project); !ok || !localID.MatchString(v.ID) {
		return false
	}
	if co, ok := b.discovered.checkouts[v.ID]; ok && co.project != v.Project {
		return false
	}
	if e := b.engines[v.ID]; e != nil && e.project != v.Project {
		return false
	}
	if p := b.created[v.ID]; p != "" && p != v.Project {
		return false
	}
	prev, found := b.index[v.ID]
	return !found || prev.Project == v.Project
}
func (b *bridge) insert(v session.Info) {
	if !b.accepts(v) {
		return
	}
	if isCLI(v.ID) {
		v = b.cli.saved[v.ID]
	}
	if _, found := b.index[v.ID]; !found {
		if !isCLI(v.ID) && !b.makeIndexRoom() {
			return
		}
		b.order = append(b.order, v.ID)
	}
	if b.cfg.Redact || strings.TrimSpace(v.Title) == "" {
		v.Title = "Claude Code · " + v.ID[len(v.ID)-6:]
	}
	v.Created = b.created[v.ID] != ""
	v.CanArchive, v.CanDelete, v.CanRename = false, false, false
	v.DeletePending = nil
	b.index[v.ID] = v
}

type desktopEdge struct{ ID, Parent string }
type chatLink struct{ parent, kind string }

// Desktop may poll from multiple plugin versions during a rolling reload.
// A missing array carries no information about that kind of chat. An empty
// one explicitly clears it. Never carry a link across project changes.
func (b *bridge) indexChats(rows []session.Info, sides, children []desktopEdge) {
	previous := b.nested
	b.nested = nil
	if len(rows) == 0 || len(sides)+len(children) > len(rows) {
		return
	}
	projects := make(map[string]string, len(rows))
	for _, r := range rows {
		if _, seen := projects[r.ID]; seen || !localID.MatchString(r.ID) || b.index[r.ID].Project != r.Project {
			projects[r.ID] = ""
			continue
		}
		projects[r.ID] = r.Project
	}
	links := make(map[string]chatLink)
	add := func(id, parent, kind string) {
		if _, duplicate := links[id]; duplicate || parent == id || projects[id] == "" || projects[id] != projects[parent] {
			links[id] = chatLink{}
			return
		}
		links[id] = chatLink{parent, kind}
	}
	for _, edge := range sides {
		add(edge.ID, edge.Parent, "side")
	}
	for _, edge := range children {
		kind := "child"
		// get_session(self) may only supply parentSessionId. Prefer the
		// explicit sideChat flag from list_sessions for that same edge.
		if edge.ID == rows[0].ID && previous[edge.ID] == (chatLink{edge.Parent, "side"}) {
			kind = "side"
		}
		add(edge.ID, edge.Parent, kind)
	}
	for id, old := range previous {
		if _, seen := links[id]; seen {
			continue
		}
		if old.kind == "child" && children == nil || old.kind == "side" && sides == nil {
			add(id, old.parent, old.kind)
		} else if project := b.index[id].Project; project != "" && projects[old.parent] == project {
			// get_session(self) can omit the link. An earlier list can also
			// omit a still-live chat retained by replace. Ask another Mod
			// before publishing it as a root, without reviving the old grant.
			if _, listed := projects[id]; !listed || id == rows[0].ID {
				b.recheckRoot(id)
			}
		}
	}
	if len(links) == 0 {
		return
	}
	// Only follow links reachable from real roots. A cycle (and its
	// descendants) has no visible ancestor and must stay in the root list.
	byParent := make(map[string][]string)
	var queue []string
	for _, row := range rows {
		if projects[row.ID] == "" {
			continue
		}
		if parent := links[row.ID].parent; parent != "" {
			byParent[parent] = append(byParent[parent], row.ID)
		} else {
			queue = append(queue, row.ID)
		}
	}
	b.nested = make(map[string]chatLink)
	for i := 0; i < len(queue); i++ {
		for _, child := range byParent[queue[i]] {
			b.nested[child] = links[child]
			queue = append(queue, child)
		}
	}
}

// Grouping is an index decision, independent of which engine happens to be
// running. Both IDs must still have their own authorized Desktop locations.
func (b *bridge) groupedChat(id string) bool {
	parent := b.nested[id].parent
	if parent == "" || b.managing[parent] != nil || b.managing[id] != nil {
		return false
	}
	project := b.index[id].Project
	if project == "" || b.index[parent].Project != project {
		return false
	}
	_, owner := b.desktopRoot(parent, project)
	_, target := b.desktopRoot(id, project)
	return owner && target
}

func (b *bridge) replace(rows []session.Info) {
	b.pruneEngines(cacheGrace)
	b.pruneOpenings()
	old, prior := b.index, b.order
	b.index = map[string]session.Info{}
	b.order = nil
	for _, v := range rows {
		if !localID.MatchString(v.ID) {
			continue
		}
		if prev, found := old[v.ID]; found && prev.Project != v.Project {
			continue
		}
		b.insert(v)
	}
	for _, id := range prior {
		if v, ok := b.cli.saved[id]; ok {
			b.insert(v)
		}
	}
	for id, e := range b.engines {
		if _, ok := b.index[id]; ok {
			continue
		}
		// The desktop list can omit the polling session itself or a new nested child.
		// An in-flight start can also outlast a sidebar refresh from
		// another project. Retain its receipt channel only for its budget.
		starting := e.job != nil && e.job.taken && e.job.start.active()
		if time.Since(e.seen) < 4*time.Second || starting {
			b.insert(old[id])
		} else {
			e.clear()
			delete(b.engines, id)
		}
	}
	// A partial sidebar refresh may omit a newly created worktree. Its
	// binding must last as long as b.created, even while the engine sleeps.
	for id, checkout := range b.discovered.checkouts {
		if _, listed := b.index[id]; !listed && b.engines[id] == nil && !checkout.pinned {
			delete(b.discovered.checkouts, id)
		}
	}
	b.indexed = time.Now()
	b.signalIndex()
}

// Called under b.mu. A newly created Desktop session can start producing
// turn events before its first scheduled poll.
func (b *bridge) bindEngine(self session.Info, sid string) *engine {
	if co, ok := b.discovered.checkouts[self.ID]; ok && (co.sid == "" || co.sid != sid || co.project != self.Project ||
		!co.current() || co.pid != 0 && !co.linked()) {
		return nil
	}
	if !b.hintAllowed(self.ID, self.Project) {
		return nil
	}
	if !isCLI(self.ID) && b.engines[self.ID] == nil && len(b.engines) >= maxDesktopRows+len(b.cli.running) {
		b.pruneEngines(engineTTL)
		if len(b.engines) >= maxDesktopRows+len(b.cli.running) {
			return nil
		}
	}
	b.insert(self)
	if b.index[self.ID].Project != self.Project {
		return nil
	}
	delete(b.dormant, self.ID)
	e := b.engines[self.ID]
	if e == nil || e.sid != sid {
		if e != nil {
			if time.Since(e.seen) < 4*time.Second {
				return nil
			}
			e.clear()
		}
		e = &engine{sid: sid, project: self.Project, createTargets: []string{}}
		b.engines[self.ID] = e
	}
	now := time.Now()
	if now.Sub(e.seen) > modeTTL {
		e.desktopWait = desktopWaitState{}
		e.clearPlanExit()
		e.planReceipt = planReceipt{}
	}
	if now.Sub(e.seen) > engineTTL {
		// A newly started engine can resume the same transcript ID.
		e.invalidateHistory()
		// A heartbeat gap alone cannot retire a separate, live native
		// callback. Suspend the old card until both sides have checked in.
		if !b.suspendNativeReview(e) {
			e.reject()
		}
		e.mode = observedMode{}
		e.management = nil
		e.modelTicket = ""
		e.startEpoch = uuid.NewString()
		e.question = nil
	}
	e.seen = now
	if !isCLI(self.ID) {
		b.stopDesktopRecovery()
	}
	delete(b.opening, self.ID)
	return e
}

func (b *bridge) live(id string) *engine {
	if isCLI(id) && !b.isCLIBound(id) {
		return nil
	}
	e := b.engines[id]
	if b.stopped || e == nil || time.Since(e.seen) > engineTTL || b.index[id].Project != e.project {
		return nil
	}
	if b.cfg.DiscoverProjects && !isCLI(id) {
		if co, ok := b.discovered.checkouts[id]; ok && (co.sid != e.sid || co.project != e.project || !co.current()) {
			return nil
		}
		if _, ok := b.project(e.project); !ok {
			return nil
		}
	}
	return e
}
