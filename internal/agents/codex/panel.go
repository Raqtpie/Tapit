package codex

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"tapit/internal/agents/worktree"
	"tapit/internal/display"
	"tapit/protocol/session"
)

// Panel is a metadata read. In particular it must not attach or resume a
// dormant thread, read a rollout or open a path supplied by an attachment.
func (c *client) Panel(ctx context.Context, q session.PanelRead) (session.Panel, error) {
	var none session.Panel
	id := nativeID(q.SessionID)
	if !q.Valid() || id == "" || ctx.Err() != nil {
		return none, errUnavailable
	}
	p, err := c.validate(ctx, id)
	if err != nil || p.ID != q.Project || !p.valid() {
		return none, errUnavailable
	}
	var read struct {
		Thread struct {
			thread
			GitInfo struct{ Branch string }
		}
	}
	if err = c.call(ctx, "thread/read", object{"threadId": id, "includeTurns": false}, &read); err != nil || read.Thread.ID != id || !p.matches(read.Thread.thread) {
		return none, errUnavailable
	}
	t := read.Thread.thread
	related, partial, err := c.panelRelations(ctx, p, t)
	if err != nil {
		return none, err
	}
	b := panelBuilder{Panel: session.Panel{SessionID: q.SessionID, Project: p.ID, Items: []session.PanelItem{}, Incomplete: partial}, redact: c.cfg.Redact}
	b.environment(ctx, p, t, read.Thread.GitInfo.Branch)
	b.progress(ctx, c, p, t)
	// Keep the return path and direct chat targets accessible even when
	// a long-running project has hundreds of recorded checkout links.
	for _, it := range related {
		if it.Kind != "agent" {
			b.append(it)
		}
	}
	panelPages(ctx, c, &b, "thread/attachment/list", id, b.attachment)
	for _, it := range related {
		if it.Kind == "agent" {
			b.append(it)
		}
	}
	if t.Status.Type == "active" || t.Status.Type == "idle" {
		panelPages(ctx, c, &b, "thread/backgroundTerminals/list", id, func(term terminal) {
			if term.Cwd != p.Dir || term.ProcessID == "" {
				b.Incomplete = true
				return
			}
			b.add("terminal", term.ProcessID, "后台终端", "", "running", "")
		})
	}
	panelPages(ctx, c, &b, "thread/metadata/list", id, b.metadata)
	// Scope may have changed while optional data was being paged. Never
	// release a partial panel if the original binding is no longer current.
	now, e := c.validate(ctx, id)
	if e != nil || ctx.Err() != nil || !p.sameBinding(now) || !now.valid() || !now.matches(t) || !b.Panel.Valid() {
		return none, errUnavailable
	}
	return b.Panel, nil
}

type panelBuilder struct {
	session.Panel
	redact      bool
	currentTree string
	seen        map[string]bool
	bytes       int
}

func (b *panelBuilder) append(it session.PanelItem) {
	if !it.Valid() || it.SessionID != "" && it.SessionID == b.SessionID {
		b.Incomplete = true
		return
	}
	if b.seen == nil {
		b.seen = map[string]bool{}
	}
	key := it.Kind + "\x00" + it.ID
	if b.seen[key] {
		return
	}
	// Bound encoded size as well as row count so URLs or escaped text cannot
	// make a panel disappear at the framing layer.
	raw, err := json.Marshal(it)
	if err != nil || len(b.Items) >= 256 || b.bytes+len(raw) > 192<<10 {
		b.Incomplete = true
		return
	}
	b.seen[key] = true
	b.bytes += len(raw)
	b.Items = append(b.Items, it)
}

func (b *panelBuilder) add(kind, key, title, detail, status, link string) {
	b.append(session.PanelItem{Kind: kind, ID: stepKey(kind + "\x00" + key), Title: title, Detail: detail, Status: status, URL: link})
}

// Scan the complete text before shortening it. Never turn a raw argument,
// secret, private path, or control character into a panel label.
func panelText(s string) string {
	if len(s) > 8192 || !display.SafeText(s) {
		return ""
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= 512 {
		return s
	}
	end := 509
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

func panelPages[T any](ctx context.Context, c *client, b *panelBuilder, method, id string, visit func(T)) {
	params := object{"threadId": id, "limit": 100}
	cursors := map[string]bool{}
	for range 4 {
		if ctx.Err() != nil || len(b.Items) >= 256 {
			break
		}
		var r struct {
			Data               []json.RawMessage
			NextCursor         string
			UnavailableTurnIDs []string
		}
		if err := c.call(ctx, method, params, &r); err != nil || r.Data == nil || len(r.Data) > 100 {
			break
		}
		if len(r.UnavailableTurnIDs) > 0 {
			b.Incomplete = true
		}
		for _, raw := range r.Data {
			var row T
			if json.Unmarshal(raw, &row) != nil || string(raw) == "null" {
				b.Incomplete = true
				continue
			}
			visit(row)
		}
		// Metadata can have empty intermediate pages. The only end marker
		// is a null cursor. Unavailable turns are not proof of no outputs.
		next := r.NextCursor
		if next == "" {
			return
		}
		if len(next) > 4096 || cursors[next] {
			break
		}
		cursors[next] = true
		params["cursor"] = next
	}
	b.Incomplete = true
}

func (b *panelBuilder) environment(ctx context.Context, p project, t thread, initial string) {
	if len(t.Environments) == 1 && t.Environments[0].EnvironmentID == "local" {
		name := ""
		if !b.redact && !p.general() && display.SafePath(filepath.Base(p.Dir)) {
			name = panelText(filepath.Base(p.Dir))
		}
		b.add("environment", "local", "本地", name, "", "")
	}
	if p.worktreeRoot != "" {
		// validate() verified this checkout against the registered workspace.
		// A recorded attachment alone never satisfies that check.
		b.currentTree = p.Dir
		name := "当前工作树"
		if base := filepath.Base(p.Dir); !b.redact && display.SafePath(base) && panelText(base) != "" {
			name = panelText(base)
		}
		b.add("worktree", "current:"+p.Dir, name, "", "current", "")
	}
	if b.redact {
		return
	}
	// Only the permission-checked project is eligible for Git inspection.
	// The branch captured at creation is not necessarily checked out now.
	if !p.general() && !p.detached && !p.multi {
		if current, _, e := worktree.Inspect(ctx, p.Dir); e == nil && current != "" && len(current) <= 256 && display.SafePath(current) {
			b.append(session.PanelItem{Kind: "branch", ID: stepKey("current:" + current), Title: current, Branch: current, Status: "current"})
			if current == initial {
				return
			}
		}
	}
	if initial != "" && len(initial) <= 256 && display.SafePath(initial) {
		b.append(session.PanelItem{Kind: "branch", ID: stepKey("created:" + initial), Title: initial, Branch: initial, Detail: "会话创建时"})
	}
}

func (b *panelBuilder) progress(ctx context.Context, c *client, p project, t thread) {
	var res struct {
		Goal *struct{ ThreadID, Objective, Status string }
	}
	if e := c.call(ctx, "thread/goal/get", object{"threadId": t.ID}, &res); e != nil {
		b.Incomplete = true
	} else if g := res.Goal; g != nil {
		if g.ThreadID != t.ID || !slices.Contains([]string{"active", "paused", "blocked", "usageLimited", "budgetLimited", "complete"}, g.Status) {
			b.Incomplete = true
		} else {
			label := panelText(g.Objective)
			if b.redact || label == "" {
				label = "当前目标"
			}
			b.add("goal", t.ID, label, "", g.Status, "")
		}
	}
	if t.Status.Type == "notLoaded" || b.redact {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.states[t.ID]; s != nil && !s.replaying && s.project.sameBinding(p) && s.turnID != "" {
		for n, v := range s.telemetry.plan {
			b.add("task", s.turnID+":"+strconv.Itoa(n), v.Text, "", v.State, "")
		}
	}
}

// Observe the host's current checklist. Never reconstruct a checklist from
// agent messages. A new turn discards this together with other telemetry.
func (c *client) observePanelPlan(data json.RawMessage) {
	var ev struct {
		ThreadID, TurnID string
		Plan             []struct{ Step, Status string }
	}
	if json.Unmarshal(data, &ev) != nil || ev.TurnID == "" || ev.Plan == nil || len(ev.Plan) > 24 {
		return
	}
	var plan []session.PlanItem
	for _, row := range ev.Plan {
		state := row.Status
		switch state {
		case "inProgress":
			state = "in_progress"
		case "pending", "completed":
		default:
			return
		}
		label := panelText(row.Step)
		if label == "" {
			return
		}
		plan = append(plan, session.PlanItem{Text: label, State: state})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.states[ev.ThreadID]; s != nil && s.turnID == ev.TurnID && s.status == "running" {
		s.telemetry.plan = plan
	}
}
