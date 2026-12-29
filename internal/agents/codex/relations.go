package codex

import (
	"context"
	"encoding/json"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

// A relation is a navigation hint from this App Server connection. It is
// neither a project registration nor a grant. Validate the entire path again
// against current-account indexes before opening the destination.
type threadRelation struct {
	kind, id, owner, projectID string
	parent                     *threadRelation
	preview                    *state // agent-only history walk, never registered for notifications
}

const maxRelationDepth = 12

func sameRelation(a, b *threadRelation) bool {
	for a != b {
		if a == nil || b == nil || a.kind != b.kind || a.id != b.id || a.owner != b.owner || a.projectID != b.projectID {
			return false
		}
		a, b = a.parent, b.parent
	}
	return true
}

func (r *threadRelation) matches(p project, t thread) bool {
	if r == nil || t.ID != r.id || nativeID(prefix+t.ID) == "" || t.ID == r.owner || t.Cwd != p.Dir || t.ProjectID != r.projectID ||
		t.Archived || t.Ephemeral || !t.localEnvironment() {
		return false
	}
	switch r.kind {
	case "side":
		if t.AttachedToThreadID != r.owner || t.ParentThreadID != "" {
			return false
		}
		if p.inferred() {
			return t.Originator == "Codex Desktop" && string(t.Source) == `"vscode"`
		}
		return string(t.Source) == `"vscode"` || string(t.Source) == `"appServer"`
	case "agent":
		if t.ParentThreadID != r.owner || t.AttachedToThreadID != "" {
			return false
		}
		// Only a user-visible thread spawn, never a reviewer or compact task.
		var origin struct {
			SubAgent struct {
				Spawn struct {
					Parent string `json:"parent_thread_id"`
				} `json:"thread_spawn"`
			}
		}
		return json.Unmarshal(t.Source, &origin) == nil && origin.SubAgent.Spawn.Parent == r.owner
	}
	return false
}

func relationParams(kind, owner string) object {
	params := object{"limit": 100, "currentAccountOnly": true, "archived": false, "modelProviders": []string{}, "sortKey": "updated_at", "useStateDbOnly": true}
	if kind == "agent" {
		params["parentThreadId"] = owner
		params["sourceKinds"] = []string{"subAgentThreadSpawn", "subAgent"}
	} else {
		params["attachedToThreadId"] = owner
		params["sourceKinds"] = []string{"vscode", "appServer"}
	}
	return params
}

func (c *client) knownRelation(id string) project {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.relations[id]
}

func (c *client) rememberRelation(p project) project {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := p.relation.id
	depth := 0
	for ancestor := p.relation; ancestor != nil; ancestor = ancestor.parent {
		depth++
		if depth > maxRelationDepth || ancestor.owner == id {
			return project{}
		}
	}
	if seen := c.relations[id]; seen.relation != nil {
		if !seen.sameBinding(p) {
			// Never let an already-open target silently change its owner.
			return project{}
		}
		return seen
	}
	if c.relations == nil {
		c.relations = make(map[string]project)
	}
	// Bound connection-local hints; refreshing a panel can restore evicted rows.
	if len(c.relations) >= 2048 {
		clear(c.relations)
	}
	if p.relation.kind == "agent" {
		p.relation.preview = &state{walks: map[string]historyWalk{}}
	}
	c.relations[id] = p
	return p
}

func (c *client) checkRelation(ctx context.Context, p project) error {
	if p.relation == nil {
		return errUnavailable
	}
	var path []*threadRelation
	for node := p.relation; node != nil; node = node.parent {
		if len(path) >= maxRelationDepth || node.parent != nil && node.owner != node.parent.id {
			return errUnavailable
		}
		path = append(path, node)
	}
	root, e := c.validateRoot(ctx, path[len(path)-1].owner)
	base := p
	base.relation = nil
	if e != nil || !root.sameBinding(base) || !root.valid() {
		return errUnavailable
	}
	for i := len(path) - 1; i >= 0; i-- {
		node := path[i]
		params := relationParams(node.kind, node.owner)
		params["includedThreadIds"] = []string{node.id}
		var rows page[thread]
		edge := p
		edge.relation = node
		if e = c.call(ctx, "thread/list", params, &rows); e != nil || len(rows.Data) != 1 || rows.NextCursor != "" || !edge.matches(rows.Data[0]) {
			return errUnavailable
		}
	}
	return nil
}

// An index can omit direct-input support even for a loaded side chat. Never
// infer it from the owning conversation or from successful subscription.
func (c *client) relationRead(ctx context.Context, p project, id string) (thread, error) {
	var result struct{ Thread thread }
	if err := c.call(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, &result); err != nil || result.Thread.ID != id || !p.matches(result.Thread) {
		return thread{}, errUnavailable
	}
	return result.Thread, nil
}

func (c *client) directInput(ctx context.Context, id string, p project, steer bool) error {
	if p.relation == nil {
		return nil
	}
	if p.relation.kind != "side" || p.relation.id != id {
		return agents.ErrPromptNotSubmitted
	}
	t, err := c.relationRead(ctx, p, id)
	if err != nil || t.CanAcceptDirectInput == nil || !*t.CanAcceptDirectInput || len(t.Status.ActiveFlags) > 0 {
		return agents.ErrPromptNotSubmitted
	}
	if !steer && t.Status.Type == "active" {
		return agents.ErrTurnBusy
	}
	if steer && t.Status.Type != "active" || !steer && t.Status.Type != "idle" {
		return agents.ErrPromptNotSubmitted
	}
	return nil
}

func (c *client) relationItem(kind string, p project, t thread) session.PanelItem {
	info := c.info(p, t)
	title, detail := panelText(info.Title), ""
	if !c.cfg.Redact {
		// Check the complete host label before truncation. Agent assignments
		// may contain internal tool input, so never use preview as their name.
		if kind == "agent" {
			title, detail = panelText(t.AgentNickname), panelText(t.AgentRole)
			if title == "" {
				title = panelText(t.Name)
			}
		} else if t.Name != "" && panelText(t.Name) == "" || t.Name == "" && panelText(t.Preview) == "" {
			title = ""
		}
	}
	if title == "" {
		title = "Codex · " + t.ID[len(t.ID)-6:]
	}
	item := session.PanelItem{Kind: kind, ID: info.ID, Title: title, Detail: detail,
		Project: p.ID, SessionID: info.ID, CanOpen: true, Status: string(c.activity(t, p))}
	if kind != "agent" {
		item.CanSend = t.CanAcceptDirectInput != nil && *t.CanAcceptDirectInput
	}
	return item
}

// thread/list hides attached chats unless given their owner. Spawned
// descendants and persistent side chats are separate, incompatible filters.
// A title search with includeAttachedThreads does not prove ownership.
func (c *client) relationRows(ctx context.Context, kind, owner string) ([]thread, bool) {
	params := relationParams(kind, owner)
	if kind == "agent" {
		delete(params, "parentThreadId")
		params["ancestorThreadId"] = owner
	}
	var rows []thread
	cursors := map[string]bool{}
	for pageNo := 0; pageNo < 5; pageNo++ {
		var result page[thread]
		if c.call(ctx, "thread/list", params, &result) != nil || result.Data == nil {
			return rows, true
		}
		for _, t := range result.Data {
			if len(rows) == 256 {
				return rows, true
			}
			rows = append(rows, t)
		}
		if result.NextCursor == "" {
			return rows, false
		}
		if cursors[result.NextCursor] {
			return rows, true
		}
		cursors[result.NextCursor] = true
		params["cursor"] = result.NextCursor
	}
	return rows, true
}

func (c *client) panelRelations(ctx context.Context, p project, t thread) ([]session.PanelItem, bool, error) {
	if !p.valid() || !p.matches(t) {
		return nil, false, errUnavailable
	}
	var items []session.PanelItem
	incomplete := false
	seen := map[string]bool{t.ID: true}
	reads := 0
	add := func(kind string, target project, row thread) {
		if seen[row.ID] {
			return
		}
		if len(items) >= 256 {
			incomplete = true
			return
		}
		// On explicit open, a fresh grant may be available even if the index
		// still marks this chat notLoaded. Do not spend this lookup budget on
		// dormant agents or wake any chat to discover a permission.
		if kind != "agent" && row.CanAcceptDirectInput == nil && !(kind == "parent" && p.relation != nil) {
			c.mu.Lock()
			s := c.states[row.ID]
			opened := s != nil && s.project.sameBinding(target)
			c.mu.Unlock()
			if opened || row.Status.Type != "notLoaded" && reads < 16 {
				reads++
				if live, e := c.relationRead(ctx, target, row.ID); e == nil {
					row.CanAcceptDirectInput = live.CanAcceptDirectInput
					row.Status = live.Status
				} else {
					// Do not expose a stale listing after a failed live check.
					incomplete = true
					return
				}
			}
		}
		if target.relation != nil {
			target = c.rememberRelation(target)
			if target.relation == nil {
				incomplete = true
				return
			}
		}
		seen[row.ID] = true
		items = append(items, c.relationItem(kind, target, row))
	}

	// Attached forks belong in the side chat list only. A regular fork
	// has its own root authorization and can also occur in the main list.
	if rel := p.relation; rel != nil {
		owner := p
		owner.relation = rel.parent
		if row, e := c.relationRead(ctx, owner, rel.owner); e == nil {
			add("parent", owner, row)
		} else {
			incomplete = true
		}
	}
	for _, kind := range []string{"side", "agent"} {
		rows, partial := c.relationRows(ctx, kind, t.ID)
		incomplete = incomplete || partial
		// Descendants can arrive before their parents. Admit a row only
		// after verifying every intervening edge in this response.
		bound := map[string]project{t.ID: p}
		for depth := 0; depth < maxRelationDepth && len(rows) > 0; depth++ {
			n := len(rows)
			pending := rows[:0]
			for _, row := range rows {
				if seen[row.ID] {
					continue
				}
				owner := row.AttachedToThreadID
				if kind == "side" && owner != t.ID {
					continue
				}
				if kind == "agent" {
					owner = row.ParentThreadID
				}
				parent, ok := bound[owner]
				if !ok {
					pending = append(pending, row)
					continue
				}
				target := parent
				target.relation = &threadRelation{kind: kind, id: row.ID, owner: owner, projectID: t.ProjectID, parent: parent.relation}
				if !target.matches(row) {
					continue
				}
				add(kind, target, row)
				if seen[row.ID] {
					bound[row.ID] = target
				}
			}
			rows = pending
			if len(rows) == n {
				break
			}
		}
		if len(rows) > 0 {
			incomplete = true
		}
	}

	// No reverse fork filter is available. Use only the same authorized
	// ordinary index as the main list, including independent root checks.
	scope, err := c.projectScope(ctx)
	if err == nil {
		// Recent local App Servers omit forkedFromId on indexed rows, even
		// when thread/read exposes it. Probe a bounded number of independently
		// authorized candidates in the same project, never their histories.
		forkReads := 0
		err = c.walkThreads(ctx, scope, "", func(destination project, row thread) bool {
			if destination.ID != p.ID || destination.Native != p.Native || seen[row.ID] {
				return true
			}
			if p.relation == nil && row.ID == t.ForkedFromID {
				add("parent", destination, row)
			} else {
				if row.ForkedFromID == "" {
					if row.CreatedAt > 0 && row.CreatedAt < t.CreatedAt {
						return true
					}
					if forkReads >= 16 {
						incomplete = true
						return true
					}
					forkReads++
					live, e := c.relationRead(ctx, destination, row.ID)
					if e != nil {
						incomplete = true
						return true
					}
					row = live
				}
				if row.ForkedFromID == t.ID {
					add("fork", destination, row)
				}
			}
			return len(items) < 256
		})
	}
	if ctx.Err() != nil {
		return nil, true, ctx.Err()
	}
	return items, incomplete || err != nil || len(items) == 256, nil
}
