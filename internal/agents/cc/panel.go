package cc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"tapit/internal/display"
	"tapit/protocol/session"
)

// Only the local bridge receives these claims. The Mod cannot provide a
// routing capability, a trusted project ID or a link to a private checkout.
type panelReport struct {
	Root       string
	Relations  []panelRelation
	Worktrees  []panelCopy
	Items      []panelObservation
	Incomplete bool
}
type panelRelation struct {
	desktopCatalogRow
	SID, Kind, Parent string
	Detached          bool
}
type panelCopy struct{ Path, Branch string }
type panelObservation struct{ Kind, Key, Title, Detail, URL, Status string }

func (b *bridge) Panel(ctx context.Context, q session.PanelRead) (session.Panel, error) {
	if !q.Valid() || ctx.Err() != nil {
		return session.Panel{}, errInactive
	}
	b.mu.Lock()
	e := b.live(q.SessionID)
	if b.stopped || b.managing[q.SessionID] != nil || b.index[q.SessionID].Project != q.Project {
		b.mu.Unlock()
		return session.Panel{}, errInactive
	}
	out := panelBuilder{Panel: session.Panel{SessionID: q.SessionID, Project: q.Project, Items: []session.PanelItem{}},
		seen: map[string]bool{}, redact: b.cfg.Redact}
	if e == nil || !e.canPanel {
		// Another Mod may have supplied the Desktop catalog while this
		// parent was asleep. No history read, activation or inferred write.
		out.catalogChats(b, nil)
		b.mu.Unlock()
		if len(out.Items) == 0 || !out.Valid() || ctx.Err() != nil {
			return session.Panel{}, errInactive
		}
		return out.Panel, nil
	}
	if e.project != q.Project || e.startEpoch == "" {
		b.mu.Unlock()
		return session.Panel{}, errInactive
	}
	root, ok := b.observedRoot(q.SessionID, e)
	epoch, tid := e.startEpoch, e.current.TID
	b.mu.Unlock()
	if !ok || root == "" {
		return session.Panel{}, errInactive
	}
	// Do not call History or wake. The session's own live Mod has to reply
	// through its existing per-engine read slot, with a fresh correlation key.
	v, err := b.queryRead(ctx, q.SessionID, q.Project, command{Op: "panel", Project: q.Project, TID: tid})
	if err != nil || v.Panel == nil {
		return session.Panel{}, errInactive
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil || b.live(q.SessionID) != e || !e.canPanel || e.startEpoch != epoch || e.current.TID != tid || b.managing[q.SessionID] != nil || e.project != q.Project || v.ID != q.SessionID || v.Project != q.Project || v.SID != e.sid {
		return session.Panel{}, errInactive
	}
	current, ok := b.observedRoot(q.SessionID, e)
	if !ok || current != root || discoveryPath(v.Panel.Root) != root {
		return session.Panel{}, errInactive
	}
	out.Incomplete = v.Panel.Incomplete
	if !isCLI(q.SessionID) {
		out.relations(b, v.Panel.Relations)
		// Older parents can miss startedBy relationships which a more
		// recent sibling has already identified in this same catalog.
		if !e.sideCatalog || !e.childCatalog || v.Panel.Incomplete {
			out.catalogChats(b, v.Panel.Relations)
		}
	}
	out.copies(b, root, v.Panel.Worktrees)
	if !out.redact && e.observations.tid == tid && tid != "" {
		for i, task := range e.observations.plan {
			out.observation(panelObservation{Kind: "task", Key: "plan-" + strconv.Itoa(i), Title: task.Text, Status: task.State})
		}
	}
	for i, item := range v.Panel.Items {
		if i >= 192 {
			out.Incomplete = true
			break
		}
		out.observation(item)
	}
	if ctx.Err() != nil || b.live(q.SessionID) != e || !out.Valid() {
		return session.Panel{}, errInactive
	}
	return out.Panel, nil
}

type panelBuilder struct {
	session.Panel
	seen   map[string]bool
	bytes  int
	redact bool
}

func panelText(text string, limit int) string {
	if len(text) > 4096 || !display.SafeText(text) {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	i := limit - 3
	for !utf8.RuneStart(text[i]) {
		i--
	}
	return text[:i] + "…"
}

func (p *panelBuilder) add(key string, row session.PanelItem) {
	if key == "" || row.Title == "" {
		return
	}
	// Display-only rows never expose the host's agent/session handle.
	digest := sha256.Sum256([]byte(p.SessionID + "\x00" + row.Kind + "\x00" + key))
	row.ID = hex.EncodeToString(digest[:16])
	if p.seen[row.ID] {
		return
	}
	raw, err := json.Marshal(row)
	if err != nil || !row.Valid() || len(p.Items) >= 256 || p.bytes+len(raw) > 56<<10 {
		p.Incomplete = true
		return
	}
	p.seen[row.ID] = true
	p.bytes += len(raw)
	p.Items = append(p.Items, row)
}

// Supply missing navigation links only. A live panel's explicit row, even
// one rejected due to a changed binding, always takes precedence.
func (p *panelBuilder) catalogChats(b *bridge, reported []panelRelation) {
	seen := make(map[string]bool, len(reported))
	for _, r := range reported {
		seen[r.ID] = true
	}
	for _, id := range b.order {
		link := b.nested[id]
		if link.parent != p.SessionID || seen[id] || !b.groupedChat(id) {
			continue
		}
		info := b.index[id]
		row := p.chatItem(info, link.kind)
		row.SessionID, row.Project, row.CanOpen = id, info.Project, true
		row.Status = "notLoaded"
		if target := b.live(id); target != nil && target.sid != "" {
			row.Status = "attached"
			row.CanSend = managementIdle(target) && target.job == nil
		}
		p.add(id, row)
	}
}

func (p *panelBuilder) chatItem(info session.Info, kind string) session.PanelItem {
	title := panelText(info.Title, 512)
	if title == "" || p.redact {
		title = "Claude Code"
	}
	return session.PanelItem{Kind: kind, Title: title}
}

// A relationship is a display hint. Only an independently authorized live
// engine at the catalog location can supply an actionable destination.
func (p *panelBuilder) relations(b *bridge, rows []panelRelation) {
	if len(rows) > 128 {
		p.Incomplete = true
		return
	}
	counts := map[string]int{}
	for _, r := range rows {
		counts[r.ID]++
	}
	for _, r := range rows {
		id := r.ID
		if id == p.SessionID || !localID.MatchString(id) || counts[id] != 1 || r.Archived || r.Remote || b.managing[id] != nil {
			continue
		}
		switch r.Kind {
		case "side", "child":
			if r.Parent != p.SessionID {
				continue
			}
		case "parent":
			if r.Parent != id {
				continue
			}
		default:
			continue
		}
		info, found := b.index[id]
		if !found || info.ID != id || !b.accepts(info) {
			continue
		}
		project, ok := b.project(info.Project)
		if !ok {
			continue
		}
		// Limit all checks to already registered roots. In particular, a Mod
		// cannot get the bridge to inspect arbitrary directories via a panel.
		cwd := discoveryPath(r.CWD)
		if cwd == "" || r.WorktreePath != "" && discoveryPath(r.WorktreePath) != cwd {
			continue
		}
		if co, linked := b.discovered.checkouts[id]; linked {
			if co.project != info.Project || co.root != project.Path || !co.current() || !co.linked() ||
				cwd != co.path && cwd != co.listed.path {
				continue
			}
		} else if cwd != project.Path || r.WorktreePath != "" {
			continue
		}
		if r.OriginCWD != "" && discoveryPath(r.OriginCWD) != project.Path && discoveryPath(r.OriginCWD) != cwd {
			continue
		}
		row := p.chatItem(info, r.Kind)
		if r.Detached {
			row.Status = "detached"
		} else {
			row.Status = "attached"
		}
		if target := b.live(id); target != nil && target.sid != "" && (r.SID == "" || r.SID == target.sid) {
			if _, ok := b.desktopRoot(id, info.Project); ok {
				row.CanOpen = true
				row.CanSend = managementIdle(target) && target.job == nil
				row.SessionID, row.Project = id, info.Project
			}
		} else if target == nil && !r.Detached && b.nested[id] == (chatLink{p.SessionID, r.Kind}) && b.groupedChat(id) {
			// An explicit tap can wake an independently indexed chat. No
			// input capability until its own live Mod has verified the target.
			row.Status = "notLoaded"
			row.CanOpen = true
			row.SessionID, row.Project = id, info.Project
		}
		p.add(id, row)
	}
}

func (p *panelBuilder) copies(b *bridge, root string, copies []panelCopy) {
	title := "本地项目"
	if p.Project == session.GeneralProject {
		title = "普通对话"
	} else if name := filepath.Base(root); !p.redact && display.SafePath(name) {
		title = name
	}
	p.add("local", session.PanelItem{Kind: "environment", Title: title, Detail: "Claude Code · 本地"})
	if p.redact || p.Project == session.GeneralProject {
		return
	}
	allowed := map[string]bool{root: true}
	if project, ok := b.project(p.Project); ok {
		allowed[project.Path] = true
		for _, co := range b.discovered.checkouts {
			if co.project == p.Project && co.root == project.Path && co.current() && co.linked() {
				allowed[co.path] = true
			}
		}
	}
	for i, r := range copies {
		if i >= 64 {
			p.Incomplete = true
			break
		}
		path := discoveryPath(r.Path)
		if !allowed[path] {
			continue
		}
		name := filepath.Base(path)
		if !display.SafePath(name) {
			continue
		}
		row := session.PanelItem{Kind: "worktree", Title: name}
		if path == root {
			row.Status = "current"
		}
		if r.Branch != "" && len(r.Branch) <= 256 && display.SafePath(r.Branch) {
			row.Branch = r.Branch
			if path == root {
				p.add(row.Branch, session.PanelItem{Kind: "branch", Title: row.Branch, Branch: row.Branch, Status: "current"})
			}
		}
		p.add(path, row)
	}
}

var panelGitHub = regexp.MustCompile("(?i)^/([a-z0-9-]{1,39}/[a-z0-9_.-]{1,100})/(pull|issues)/([1-9][0-9]{0,11})$")

func (p *panelBuilder) observation(item panelObservation) {
	if p.redact && item.Kind != "agent" {
		return
	}
	key := item.Key
	row := session.PanelItem{Title: panelText(item.Title, 512)}
	switch item.Kind {
	case "agent":
		if key == "" || len(key) > 256 {
			return
		}
		row.Kind = "agent"
		switch item.Status {
		case "pending", "running", "waiting", "idle", "completed", "failed", "killed", "paused":
			row.Status = item.Status
		}
		if p.redact || row.Title == "" {
			row.Title = "Agent"
		}
		if !p.redact {
			row.Detail = panelText(item.Detail, 1024)
		}
	case "task":
		if key == "" || len(key) > 256 {
			return
		}
		switch item.Status {
		case "pending", "in_progress", "completed":
		default:
			return
		}
		row.Kind, row.Status = "task", item.Status
	case "memory":
		n, err := strconv.Atoi(item.Key)
		if err != nil || n < 1 || n > 4096 {
			return
		}
		switch item.Title {
		case "AutoMem":
			row.Title = "自动记忆"
		case "Project":
			row.Title = "项目指令"
		case "Local":
			row.Title = "本地指令"
		case "User":
			row.Title = "用户指令"
		case "Managed":
			row.Title = "托管指令"
		default:
			return
		}
		row.Kind, row.Detail = "environment", "上下文已载入 "+strconv.Itoa(n)+" 项"
		key = "memory-" + item.Title
	case "skill", "file", "mcp":
		if !display.SafePath(item.Title) {
			return
		}
		row.Kind = "source"
		key = item.Kind + "-" + item.Title
		switch item.Kind {
		case "file":
			row.Status = "read"
		case "skill":
			row.Kind = "skill"
		case "mcp":
			row.Detail = "MCP"
		}
	case "pr", "issue", "web":
		if len(item.URL) > 2048 || !display.SafeText(item.URL) || strings.ContainsAny(item.URL, "\\?#%") {
			return
		}
		u, err := url.Parse(item.URL)
		if err != nil || u.User != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() != u.Host {
			return
		}
		row.Kind = "source"
		if item.Kind == "web" {
			_, ipErr := netip.ParseAddr(u.Host)
			if ipErr == nil || !strings.Contains(u.Host, ".") || strings.HasSuffix(u.Host, ".local") || strings.HasSuffix(u.Host, ".localhost") || u.Path != "" && u.Path != "/" {
				return
			}
			row.Title, row.URL = u.Host, "https://"+u.Host
			row.Detail = "WebFetch"
		} else {
			m := panelGitHub.FindStringSubmatch(u.Path)
			if !strings.EqualFold(u.Host, "github.com") || m == nil || !display.SafePath(m[1]) {
				return
			}
			row.Title = m[1] + "#" + m[3]
			row.URL = "https://github.com" + u.Path
			row.Status = "mentioned"
			row.Detail = "GitHub Issue"
			if strings.EqualFold(m[2], "pull") {
				row.Kind, row.Detail = "pr", "GitHub PR"
				switch item.Status {
				case "event":
					row.Status = "event"
					row.Detail = "GitHub · 最近事件"
				case "merged-event":
					row.Status = "merged-event"
					row.Detail = "GitHub · 收到合并事件"
				}
			}
		}
		key = strings.ToLower(row.URL)
	default:
		return
	}
	p.add(key, row)
}
