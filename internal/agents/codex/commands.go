package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"tapit/internal/display"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Only the host supplies skill paths. The phone receives a description and
// an opaque handle tied to this connection, target and command revision.
type slashCommand struct {
	session.Command
	path, skillName string
}

type slashSkill struct {
	Name, Description, ShortDescription, Path, Scope, PluginID string
	Interface                                                  struct{ ShortDescription string }
	Enabled                                                    bool
}

func skillWord(name string) bool {
	if name == "" || len(name) > 128 || !display.SafeText(name) {
		return false
	}
	for i, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && !(i > 0 && (r == '-' || r == '.')) {
			return false
		}
	}
	return true
}

func reservedCommand(name string) bool {
	// Exclude names which could be mistaken for local shortcuts, host
	// management, permission controls or shell operations.
	switch strings.ToLower(name) {
	case "btw", "model", "effort", "sessions", "details", "compact", "review", "login", "logout", "credentials", "auth",
		"approve", "approval", "approvals", "permissions", "permission", "settings", "config", "plugin", "plugins", "mcp",
		"plan", "reasoning", "fast", "diff", "status", "worktree", "goal", "persistent", "pin", "project", "usage", "init",
		"new", "open", "side", "fork", "resume", "rename", "delete", "archive", "shell", "terminal", "exec", "bash":
		return true
	}
	return false
}

// Only accept installed skills returned for this cwd. A workspace skill
// cannot claim another project or masquerade as an installed plugin.
func (s slashSkill) menuName(home string, p project) (name, source string) {
	if !filepath.IsAbs(s.Path) || filepath.Base(s.Path) != "SKILL.md" || filepath.Clean(s.Path) != s.Path {
		return "", ""
	}
	profile := filepath.IsAbs(home) && filepath.Dir(home) != home && filepath.Clean(home) == home
	under := func(root string) bool {
		rel, err := filepath.Rel(root, s.Path)
		return err == nil && filepath.IsLocal(rel)
	}
	if s.PluginID != "" {
		// Desktop qualifies skills as plugin:skill. Use the short spelling
		// for duplicate labels and opaque app IDs, but retain the server's
		// exact name for structured dispatch. Never forward a plugin path.
		owner, leaf, ok := strings.Cut(s.Name, ":")
		plugin, market, qualified := strings.Cut(s.PluginID, "@")
		if !ok || !qualified || !profile || s.Scope != "user" || plugin != owner ||
			!skillWord(leaf) || !skillWord(market) {
			return "", ""
		}
		opaque := strings.HasPrefix(owner, "app-") && len(owner) == 36
		if opaque {
			if _, err := uuid.Parse(owner[4:]); err != nil || reservedCommand(leaf) {
				return "", ""
			}
		} else if !skillWord(owner) {
			return "", ""
		}
		if !under(filepath.Join(home, "plugins", "cache", market, owner)) {
			return "", ""
		}
		if opaque || strings.EqualFold(owner, leaf) && !reservedCommand(leaf) {
			return leaf, "plugin"
		}
		return s.Name, "plugin"
	}
	if !skillWord(s.Name) || reservedCommand(s.Name) {
		return "", ""
	}
	switch s.Scope {
	case "repo":
		if underProject(p, s.Path) {
			return s.Name, "skill"
		}
	case "system":
		if profile && under(filepath.Join(home, "skills", ".system")) {
			return s.Name, "skill"
		}
	case "user":
		if profile && under(filepath.Join(home, "skills")) && !under(filepath.Join(home, "skills", ".system")) {
			return s.Name, "user"
		}
		if dir, err := os.UserHomeDir(); err == nil && home == filepath.Join(dir, ".codex") &&
			under(filepath.Join(dir, ".agents", "skills")) {
			return s.Name, "user"
		}
	}
	return "", ""
}

func (s slashSkill) installedFile() (os.FileInfo, bool) {
	canonical, err := filepath.EvalSymlinks(s.Path)
	if err != nil || canonical != s.Path {
		return nil, false
	}
	file, err := os.Lstat(s.Path)
	return file, err == nil && file.Mode().IsRegular()
}

func (c *client) slashCommands(ctx context.Context, target inputTarget, nonce string, reload bool) ([]slashCommand, bool) {
	p := target.project
	handle := func(name string, revision any) string {
		raw, _ := json.Marshal([]any{nonce, p.ID, p.Dir, p.Native, target.id, target.turnID, target.status, name, revision})
		return stepKey(string(raw))
	}
	items := []slashCommand{
		{Command: session.Command{ID: handle("compact", nil), Name: "compact", Source: "builtin", Description: "压缩当前会话的上下文"}},
		{Command: session.Command{ID: handle("review", nil), Name: "review", Source: "builtin", Description: "审查未提交的更改，或按填写的说明审查", Args: true}},
	}
	if target.status == "inProgress" {
		items = nil
	} else if mode := target.options.CollaborationMode.Mode; mode == "default" || mode == "plan" {
		description := "切换到计划模式，先讨论方案再执行"
		if mode == "plan" {
			description = "退出计划模式，恢复默认模式"
		}
		items = append(items, slashCommand{Command: session.Command{
			ID: handle("plan", mode), Name: "plan", Description: description, Source: "builtin",
		}})
	}
	if target.side {
		items = append(items, slashCommand{Command: session.Command{ID: handle("btw", nil), Name: "btw", Description: "在独立侧边会话中提问，保留主会话上下文", Source: "builtin", Args: true}})
	}
	if target.status == "inProgress" {
		return items, false
	}
	var result struct {
		Data []struct {
			Cwd    string
			Skills []slashSkill
			Errors []struct{}
		}
	}
	params := object{"cwds": []string{p.Dir}, "forceReload": reload}
	if c.call(ctx, "skills/list", params, &result) != nil || len(result.Data) != 1 ||
		result.Data[0].Cwd != p.Dir || result.Data[0].Skills == nil {
		return items, true
	}
	entry := result.Data[0]
	partial := len(entry.Errors) != 0
	// One spelling must identify one enabled skill, even when another
	// scope also defines it. Never let a skill shadow a built-in command.
	names := map[string]int{}
	spellings := map[string]int{}
	type candidate struct {
		slashSkill
		name, source string
	}
	var candidates []candidate
	for _, s := range entry.Skills {
		if !s.Enabled {
			continue
		}
		names[strings.ToLower(s.Name)]++
		name, source := s.menuName(c.serverHome, p)
		if name == "" || s.PluginID != "" && slices.Contains(target.options.DisabledPluginIDs, s.PluginID) {
			continue
		}
		spellings[strings.ToLower(name)]++
		candidates = append(candidates, candidate{s, name, source})
	}
	for _, candidate := range candidates {
		s, name, source := candidate.slashSkill, candidate.name, candidate.source
		if len(items) >= 192 {
			partial = true
			break
		}
		if names[strings.ToLower(s.Name)] != 1 || spellings[strings.ToLower(name)] != 1 {
			partial = true
			continue
		}
		file, ok := s.installedFile()
		if !ok {
			partial = true
			continue
		}
		description := s.Interface.ShortDescription
		if description == "" {
			description = s.ShortDescription
		}
		if description == "" {
			description = s.Description
		}
		if c.cfg.Redact || strings.Contains(description, p.Dir) || c.serverHome != "" && strings.Contains(description, c.serverHome) {
			description = ""
		}
		revision := []any{s, file.Size(), file.ModTime().UnixNano()}
		cmd := session.Command{ID: handle(s.Name, revision), Name: name, Description: panelText(description), Source: source, Args: true}
		if !cmd.Valid() {
			partial = true
			continue
		}
		items = append(items, slashCommand{Command: cmd, path: s.Path, skillName: s.Name})
	}
	return items, partial
}

// Discovery may take time. Validate membership, idle state and the latest
// turn again after scanning and immediately before returning or dispatching.
func (c *client) commandMenu(ctx context.Context, id, projectID string, reload, includeSide bool) (inputTarget, []slashCommand, bool, error) {
	target, err := c.commandTarget(ctx, id, projectID, includeSide)
	if err != nil {
		return inputTarget{}, nil, false, err
	}
	c.mu.Lock()
	nonce := c.commandNonces[id]
	if nonce == "" && !reload {
		if c.commandNonces == nil || len(c.commandNonces) >= 2048 {
			c.commandNonces = make(map[string]string)
		}
		nonce = uuid.NewString()
		c.commandNonces[id] = nonce
	}
	c.mu.Unlock()
	if nonce == "" {
		return inputTarget{}, nil, false, errUnavailable
	}
	items, partial := c.slashCommands(ctx, target, nonce, reload)
	now, err := c.commandTarget(ctx, id, projectID, includeSide)
	if err != nil || !now.same(target) {
		return inputTarget{}, nil, false, errUnavailable
	}
	return target, items, partial, nil
}

func (c *client) Commands(ctx context.Context, q session.CommandsRead) (session.Commands, error) {
	var zero session.Commands
	if !q.Valid() {
		return zero, errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return zero, err
	}
	defer unlock()
	_, items, partial, err := c.commandMenu(ctx, id, q.Project, false, q.IncludeSideChat)
	if err != nil {
		return zero, err
	}
	result := session.Commands{SessionID: q.SessionID, Project: q.Project, Incomplete: partial}
	for _, item := range items {
		result.Items = append(result.Items, item.Command)
	}
	return result, nil
}

func (c *client) RunCommand(ctx context.Context, q session.RunCommand) (session.CommandResult, error) {
	var zero session.CommandResult
	if !q.Valid() {
		return zero, errUnavailable
	}
	id := nativeID(q.SessionID)
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return zero, err
	}
	defer unlock()
	target, items, _, err := c.commandMenu(ctx, id, q.Project, true, q.SideChat)
	if err != nil {
		return zero, err
	}
	for _, cmd := range items {
		side := cmd.Source == "builtin" && cmd.Name == "btw"
		if cmd.ID == q.ID && side == q.SideChat && (q.Args == "" || cmd.Args) {
			// Consume before dispatch. Even if the host reply is lost and
			// no new turn is visible yet, a retry cannot reuse this menu.
			c.mu.Lock()
			delete(c.commandNonces, id)
			c.mu.Unlock()
			if cmd.Source == "builtin" && cmd.Name == "plan" {
				text, err := c.togglePlan(ctx, target)
				if err != nil {
					return zero, err
				}
				return session.CommandResult{SessionID: q.SessionID, Project: q.Project, ID: q.ID, Text: text}, nil
			}
			if side {
				child, err := c.askSide(ctx, target, q.Args)
				if err != nil {
					return zero, err
				}
				return session.CommandResult{SessionID: q.SessionID, Project: q.Project, ID: q.ID, SideSessionID: child}, nil
			}
			if err := c.dispatchSlash(ctx, target, cmd, q.Args); err != nil {
				return zero, err
			}
			return session.CommandResult{SessionID: q.SessionID, Project: q.Project, ID: q.ID, Started: true}, nil
		}
	}
	return zero, errUnavailable
}

func (c *client) dispatchSlash(ctx context.Context, target inputTarget, cmd slashCommand, args string) error {
	if ctx.Err() != nil {
		return errUnavailable
	}
	params := object{"threadId": target.id}
	var method string
	switch {
	case cmd.Source == "builtin" && cmd.Name == "compact":
		var ack *struct{}
		if c.call(ctx, "thread/compact/start", params, &ack) != nil || ack == nil {
			return errUnavailable
		}
		return nil
	case cmd.Source == "builtin" && cmd.Name == "review":
		method = "review/start"
		params["delivery"] = "inline"
		params["target"] = object{"type": "uncommittedChanges"}
		if args != "" {
			params["target"] = object{"type": "custom", "instructions": args}
		}
	case cmd.path != "" && cmd.skillName != "":
		method = "turn/start"
		if target.project.worktreeRoot != "" {
			setCheckout(params, target.project.Dir)
		}
		text := "$" + cmd.skillName
		if args != "" {
			text += " " + args
		}
		params["input"] = []object{
			{"type": "text", "text": text, "text_elements": []any{}},
			{"type": "skill", "name": cmd.skillName, "path": cmd.path},
		}
	default:
		return errUnavailable
	}
	var result struct {
		ReviewThreadID string
		Turn           turn
	}
	if c.call(ctx, method, params, &result) != nil || result.Turn.ID == "" || result.Turn.ID == target.turnID ||
		method == "review/start" && result.ReviewThreadID != target.id ||
		result.Turn.Status != "inProgress" && result.Turn.Status != "completed" {
		return errUnavailable
	}
	// A turn notification can beat the receipt. Never overwrite it or
	// manufacture a subscription for a thread opened only on Desktop.
	c.mu.Lock()
	defer c.mu.Unlock()
	if s := c.states[target.id]; s != nil && s.project.sameBinding(target.project) && s.turnID == target.turnID {
		s.syncTurn(result.Turn)
	}
	return nil
}

// Create an attached chat, never a regular fork. The native receipt must
// identify the correct owner and project. Send independently verifies its
// indexed relationship and direct input support before the first turn.
func (c *client) askSide(ctx context.Context, target inputTarget, text string) (string, error) {
	if !target.side || !c.cfg.Create || strings.TrimSpace(text) == "" || ctx.Err() != nil {
		return "", errUnavailable
	}
	var reply threadResult
	params := object{"threadId": target.id, "attachToSource": true, "excludeTurns": true}
	if err := c.call(ctx, "thread/fork", params, &reply); err != nil {
		return "", err
	}
	row := reply.Thread
	p := target.project
	p.relation = &threadRelation{kind: "side", id: row.ID, owner: target.id, projectID: p.Native}
	if !p.matches(row) || row.ForkedFromID != "" && row.ForkedFromID != target.id ||
		c.rememberRelation(p).relation == nil {
		return "", errUnavailable
	}
	child := prefix + row.ID
	if err := c.Send(ctx, message.Send{SessionID: child, Text: text}); err != nil {
		return "", err
	}
	return child, nil
}
