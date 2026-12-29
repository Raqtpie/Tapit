package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"tapit/protocol/session"
)

type nativeProject struct {
	ID, Name string
	Roots    []struct{ Path string }
}
type page[T any] struct {
	Data       []T
	NextCursor string
}
type runtimeStatus struct {
	Type        string
	ActiveFlags []string
}
type threadEnvironment struct {
	EnvironmentID, Cwd    string
	RuntimeWorkspaceRoots []string
}
type thread struct {
	HistoryMode                                                           string
	ID, Name, Preview, Cwd, ProjectID, ParentThreadID, AttachedToThreadID string
	ForkedFromID, AgentNickname, AgentRole                                string
	CanAcceptDirectInput                                                  *bool
	Model, ReasoningEffort, Originator                                    string
	Source                                                                json.RawMessage
	Environments                                                          []threadEnvironment
	CreatedAt                                                             int64
	Status                                                                runtimeStatus
	Ephemeral, Archived                                                   bool
}
type threadResult struct {
	commandSettings
	InitialTurnsPage       page[turn]
	Thread                 thread
	Model, ReasoningEffort string
	ModelProvider          string
	ServiceTier            json.RawMessage
}

func (c *client) lookup(ctx context.Context, dir string) (nativeProject, error) {
	var found nativeProject
	rows, err := c.nativeProjects(ctx)
	if err != nil {
		return found, err
	}
	for _, p := range rows {
		for _, r := range p.Roots {
			if r.Path != dir {
				continue
			}
			if len(p.Roots) != 1 || found.ID != "" {
				return found, errors.New("select a unique single-root Codex project")
			}
			found = p
		}
	}
	return found, nil
}
func (t thread) localConversation() bool {
	if nativeID(prefix+t.ID) == "" || t.Archived || t.Ephemeral || t.ParentThreadID != "" || t.AttachedToThreadID != "" {
		return false
	}
	switch string(t.Source) {
	case "", "null", `"vscode"`, `"appServer"`:
	default:
		return false
	}
	return t.localEnvironment()
}
func (t thread) localEnvironment() bool {
	// Unloaded threads have null environments. Do not bind a remote or
	// ambiguous live selection even if its cwd looks like a local path.
	return len(t.Environments) == 0 || len(t.Environments) == 1 && t.Environments[0].EnvironmentID == "local" && t.Environments[0].Cwd == t.Cwd
}
func (p project) matches(t thread) bool {
	if p.worktreeRoot != "" && len(t.Environments) == 1 && !slices.Equal(t.Environments[0].RuntimeWorkspaceRoots, []string{p.Dir}) {
		return false
	}
	if p.relation != nil {
		return p.relation.matches(p, t)
	}
	if p.inferred() && (t.Originator != "Codex Desktop" || string(t.Source) != `"vscode"`) {
		return false
	}
	return t.localConversation() && p.Dir != "" && t.Cwd == p.Dir && ((t.ProjectID == "" && !p.requireID) || (t.ProjectID != "" && t.ProjectID == p.Native))
}
func (p project) valid() bool {
	d, err := directory(p.Dir)
	return err == nil && d == p.Dir
}
func (c *client) threads(ctx context.Context, p project, id string) ([]thread, error) {
	var rows []thread
	err := c.walkThreads(ctx, []project{p}, id, func(_ project, t thread) bool { rows = append(rows, t); return true })
	return rows, err
}

// The native cwd filter only matches exact roots. It is appropriate for
// explicit registrations, but excludes Desktop subdirectories, rootless
// projects and projectless workspaces. Discovery resolves indexed metadata
// against the current host catalog before exposing any row.
func (c *client) walkThreads(ctx context.Context, scope []project, id string, visit func(project, thread) bool) error {
	index := c.indexFor(ctx, scope, id)
	params := object{"limit": 100, "currentAccountOnly": true, "modelProviders": []string{}, "sourceKinds": []string{"vscode", "appServer"}, "archived": false, "sortKey": "updated_at", "useStateDbOnly": true}
	if !c.cfg.DiscoverProjects {
		switch len(index.dirs) {
		case 0:
			return nil
		case 1:
			params["cwd"] = index.dirs[0]
		default:
			params["cwd"] = index.dirs
		}
	}
	if id != "" {
		params["includedThreadIds"] = []string{id}
	}
	emitted, cursors := map[string]bool{}, map[string]bool{}
	for {
		var rows page[thread]
		if err := c.call(ctx, "thread/list", params, &rows); err != nil {
			return err
		}
		for _, t := range rows.Data {
			if (id != "" && t.ID != id) || emitted[t.ID] {
				continue
			}
			p, ok := index.resolve(t)
			if !ok {
				continue
			}
			emitted[t.ID] = true
			if !visit(p, t) {
				return nil
			}
		}
		if rows.NextCursor == "" || id != "" {
			return nil
		}
		if cursors[rows.NextCursor] {
			return errUnavailable
		}
		cursors[rows.NextCursor] = true
		params["cursor"] = rows.NextCursor
	}
}

func (c *client) info(p project, t thread) session.Info {
	title := t.Name
	if strings.TrimSpace(title) == "" {
		title = session.FirstTitle(t.Preview)
	}
	if c.cfg.Redact || strings.TrimSpace(title) == "" {
		title = "Codex · " + t.ID[len(t.ID)-6:]
	}
	chars := []rune(strings.TrimSpace(title))
	return session.Info{ID: prefix + t.ID, Project: p.ID, Title: string(chars[:min(len(chars), 76)]), Model: t.Model, Effort: t.ReasoningEffort}
}

// Read only metadata already returned by thread/list and our live events.
// Listing the home screen must not resume idle threads.
func (c *client) activity(t thread, p project) session.Activity {
	switch t.Status.Type {
	case "active":
		if slices.Contains(t.Status.ActiveFlags, "waitingOnApproval") || slices.Contains(t.Status.ActiveFlags, "waitingOnUserInput") {
			return session.Pending
		}
	case "idle", "notLoaded":
		return session.Idle
	case "systemError":
		return session.Failed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.states[t.ID]; s != nil && s.project.sameBinding(p) && !s.replaying && s.status == "running" {
		if s.openQuestion() != nil {
			return session.Pending
		}
		for _, r := range s.pending {
			if !r.used && r.msg.TurnID == s.turnID && r.msg.ActiveAt(time.Now().UnixMilli()) {
				return session.Pending
			}
		}
		return session.Running
	}
	if t.Status.Type == "active" {
		return session.Running
	}
	return session.Unknown
}

type nativeModel struct {
	Model, DisplayName, DefaultReasoningEffort string
	Hidden                                     bool
	ServiceTiers                               []struct{ ID string }
	SupportedReasoningEfforts                  []struct{ ReasoningEffort string }
}

func (c *client) nativeCatalog(ctx context.Context) ([]nativeModel, error) {
	return c.providerCatalog(ctx, "")
}

func (c *client) providerCatalog(ctx context.Context, provider string) ([]nativeModel, error) {
	var out []nativeModel
	params := object{"limit": 100}
	if provider != "" {
		params["modelProvider"] = provider
	}
	seen := map[string]bool{}
	for {
		var res page[nativeModel]
		if err := c.call(ctx, "model/list", params, &res); err != nil {
			return nil, err
		}
		for _, m := range res.Data {
			if m.Hidden || m.Model == "" {
				continue
			}
			out = append(out, m)
		}
		if res.NextCursor == "" {
			break
		}
		if seen[res.NextCursor] {
			return nil, errUnavailable
		}
		seen[res.NextCursor] = true
		params["cursor"] = res.NextCursor
	}
	return out, nil
}
func (c *client) catalog(ctx context.Context) ([]session.Model, error) {
	rows, err := c.nativeCatalog(ctx)
	if err != nil {
		return nil, err
	}
	return modelCatalog(rows), nil
}

func modelCatalog(rows []nativeModel) []session.Model {
	var out []session.Model
	for _, m := range rows {
		item := session.Model{ID: m.Model, Name: m.DisplayName, Fast: m.supportsFast(), Efforts: []string{}}
		if item.Name == "" {
			item.Name = m.Model
		}
		for _, e := range m.SupportedReasoningEfforts {
			item.Efforts = append(item.Efforts, e.ReasoningEffort)
		}
		out = append(out, item)
	}
	return out
}
func (c *client) List(ctx context.Context, q session.List) (session.Snapshot, error) {
	r := session.Snapshot{Agent: "codex", Sessions: []session.Info{}}
	if q.Agent != "codex" || !q.Valid() {
		return r, errUnavailable
	}
	if q.Offset == 0 {
		r.Models, _ = c.catalog(ctx)
	}
	scope, err := c.projectScope(ctx)
	if err != nil {
		return r, err
	}
	seen := map[string]bool{}
	if parent := c.newChatDirectory(scope); (q.Project == "" || q.Project == session.GeneralProject) && parent != "" {
		r.Projects = append(r.Projects, session.Project{ID: session.GeneralProject, Name: "普通对话", CanCreate: true, StartPermissions: c.startProfiles(ctx, parent).startChoices()})
		seen[session.GeneralProject] = true
	}
	for _, p := range scope {
		if q.Project != "" && q.Project != p.ID {
			continue
		}
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		name := p.Name
		if c.cfg.Redact && !p.general() {
			if p.Dir == "" {
				name = "Codex · " + p.ID[len(p.ID)-6:]
			} else {
				name = filepath.Base(p.Dir)
			}
		}
		target := session.Project{ID: p.ID, Name: name, CanCreate: c.cfg.Create && p.creatable() && p.valid()}
		if target.CanCreate {
			target.StartPermissions = c.startProfiles(ctx, p.Dir).startChoices()
		}
		r.Projects = append(r.Projects, target)
	}
	// Resolve against every owner first. Filtering the catalog earlier could
	// make an ambiguous thread appear to belong to a single project.
	err = c.walkThreads(ctx, scope, "", func(p project, t thread) bool {
		if q.Project != "" && p.ID != q.Project {
			return true
		}
		if p.inferred() && !seen[p.ID] {
			r.Projects = append(r.Projects, session.Project{ID: p.ID, Name: p.Name})
			seen[p.ID] = true
		}
		if q.Offset > 0 {
			q.Offset--
			return true
		}
		if len(r.Sessions) == 32 {
			r.More = true
			// Every page carries the entire project catalog. Continue
			// collecting inferred groups even past the visible page.
			return c.cfg.DiscoverProjects
		}
		info := c.info(p, t)
		info.CanArchive = c.manageable(p, t)
		info.CanDelete = info.CanArchive
		info.CanRename = info.CanArchive
		if q.IncludeActivity {
			info.Activity = c.activity(t, p)
		}
		r.Sessions = append(r.Sessions, info)
		return true
	})
	if len(seen) == 0 && (!c.cfg.DiscoverProjects || q.Project != "" && q.Project != session.GeneralProject) {
		return r, errUnavailable
	}
	return r, err
}
func (c *client) validate(ctx context.Context, id string) (project, error) {
	if p := c.knownRelation(id); p.relation != nil {
		if p.relation.kind != "side" {
			return project{}, errUnavailable
		}
		if err := c.checkRelation(ctx, p); err != nil {
			return project{}, err
		}
		return p, nil
	}
	return c.validateRoot(ctx, id)
}
func (c *client) validateRoot(ctx context.Context, id string) (project, error) {
	if id == "" {
		return project{}, errUnavailable
	}
	scope, err := c.projectScope(ctx)
	if err != nil {
		return project{}, err
	}
	var found project
	err = c.walkThreads(ctx, scope, id, func(p project, _ thread) bool { found = p; return false })
	if err != nil {
		return project{}, err
	}
	if found.ID == "" {
		return project{}, errUnavailable
	}
	return found, nil
}
