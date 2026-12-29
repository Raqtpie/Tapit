package cc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/session"
)

// Never use a phone-supplied command name. The phone sees a reference bound
// to one engine, registration, turn, and exact native command description.
type commandEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Plugin      string `json:"plugin,omitempty"`
}
type commandList struct {
	Registration string
	TID          string
	Items        []commandEntry
	Incomplete   bool
}
type commandReceipt struct {
	Name, Text, TID string
}
type composerDispatch struct {
	ctx       context.Context
	epoch, id string
	armed     bool
	selected  string
}

const composerTimeout = 9500 * time.Millisecond

var commandWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]*)*$`)

func (c commandEntry) allowed() bool {
	if len(c.Name) > 128 || !commandWord.MatchString(c.Name) || len(c.Description) > 512 {
		return false
	}
	if c.Source != "builtin" {
		// Do not let a file or plugin present itself as a local shortcut,
		// native setting, management action or terminal control.
		switch strings.ToLower(c.Name[strings.LastIndexByte(c.Name, ':')+1:]) {
		case "model", "effort", "sessions", "details", "context", "compact", "auth", "login", "logout",
			"credentials", "approve", "approval", "approvals", "permissions", "permission", "config", "settings",
			"plugin", "plugins", "reload-plugins", "mcp", "shell", "terminal", "exec", "bash",
			"resume", "new", "clear", "rename", "archive", "delete", "exit":
			return false
		}
	}
	// Built-in panels, MCP prompts, and Tapit's private effort shims are
	// not phone actions. Plugin skills must identify their own namespace.
	switch c.Source {
	case "builtin":
		return c.Plugin == "" && (c.Name == "compact" || c.Name == "context")
	case "user":
		return c.Plugin == "" && !strings.HasPrefix(strings.ToLower(c.Name), "tapit-cc:")
	case "plugin":
		return c.Plugin != "" && !strings.EqualFold(c.Plugin, "tapit-cc") && !strings.Contains(c.Plugin, ":") &&
			strings.HasPrefix(c.Name, c.Plugin+":")
	}
	return false
}

func commandMenu(id string, e *engine, list *commandList) (session.Commands, bool) {
	if list == nil || list.Items == nil || len(list.Items) > 192 || !planHookUUID(list.Registration) || list.TID != e.current.TID {
		return session.Commands{}, false
	}
	out := session.Commands{SessionID: id, Project: e.project, Items: []session.Command{}, Incomplete: list.Incomplete}
	count := map[string]int{}
	for _, item := range list.Items {
		count[strings.ToLower(item.Name)]++
	}
	for _, item := range list.Items {
		if !item.allowed() || count[strings.ToLower(item.Name)] != 1 {
			continue
		}
		raw, _ := json.Marshal([]any{id, e.project, e.sid, e.startEpoch, list.Registration, list.TID, item})
		hash := sha256.Sum256(raw)
		out.Items = append(out.Items, session.Command{ID: hex.EncodeToString(hash[:]), Name: item.Name,
			Description: item.Description, Source: item.Source, Args: item.Name != "context"})
	}
	return out, out.Valid()
}

// Called under b.mu. No wake, transcript lookup, CLI resume, or fallback.
func (b *bridge) composerTarget(id, projectID string, prediction bool) *engine {
	e := b.live(id)
	if !managementIdle(e) || e.project != projectID || b.managing[id] != nil || e.startEpoch == "" {
		return nil
	}
	if isCLI(id) {
		if !prediction || b.cli.running[id].first {
			return nil
		}
	}
	root, ok := b.observedRoot(id, e)
	if !ok || e.observations.rootID == "" || hintIdentity(project{Path: root}) != e.observations.rootID {
		return nil
	}
	if prediction {
		if !e.canPredict || e.current.State != "completed" || e.current.ApprovalExpired || e.current.TID == "" || e.current.TID == "idle" {
			return nil
		}
	} else if !e.canCommands {
		return nil
	}
	return e
}

func (b *bridge) Commands(ctx context.Context, q session.CommandsRead) (session.Commands, error) {
	if !q.Valid() || !localID.MatchString(q.SessionID) {
		return session.Commands{}, errInactive
	}
	b.mu.Lock()
	e := b.composerTarget(q.SessionID, q.Project, false)
	if e == nil || e.job != nil {
		b.mu.Unlock()
		return session.Commands{}, errInactive
	}
	epoch, tid := e.startEpoch, e.current.TID
	b.mu.Unlock()
	v, err := b.queryRead(ctx, q.SessionID, q.Project, command{Op: "commands", Project: q.Project, TID: tid})
	if err != nil {
		return session.Commands{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil || b.composerTarget(q.SessionID, q.Project, false) != e || e.job != nil || e.startEpoch != epoch || e.current.TID != tid {
		return session.Commands{}, errInactive
	}
	menu, ok := commandMenu(q.SessionID, e, v.CommandList)
	if !ok {
		return session.Commands{}, errInactive
	}
	root, _ := b.observedRoot(q.SessionID, e)
	for i := range menu.Items {
		if b.cfg.Redact || strings.Contains(menu.Items[i].Description, root) {
			menu.Items[i].Description = ""
		}
	}
	return menu, nil
}

func (b *bridge) RunCommand(ctx context.Context, q session.RunCommand) (session.CommandResult, error) {
	if !q.Valid() || !q.Confirmed || !localID.MatchString(q.SessionID) || len(q.ID) != 64 {
		return session.CommandResult{}, errInactive
	}
	if _, err := hex.DecodeString(q.ID); err != nil {
		return session.CommandResult{}, errInactive
	}
	ctx, cancel := context.WithTimeout(ctx, composerTimeout)
	defer cancel()
	v, err := b.call(ctx, q.SessionID, command{Op: "runCommand", Project: q.Project, Text: q.Args,
		composer: &composerDispatch{ctx: ctx, id: q.ID}})
	if err != nil || v.CommandResult == nil {
		return session.CommandResult{}, errInactive
	}
	out := session.CommandResult{SessionID: q.SessionID, Project: q.Project, ID: q.ID,
		Text: v.CommandResult.Text, Started: v.CommandResult.TID != ""}
	if !out.Valid() {
		return session.CommandResult{}, errInactive
	}
	return out, nil
}

func (b *bridge) currentComposer(e *engine, c *command) bool {
	s := c.composer
	return e != nil && s != nil && s.ctx.Err() == nil && b.composerTarget(c.ID, c.Project, c.Op == "predict") == e &&
		s.epoch == e.startEpoch && c.SID == e.sid && c.TID == e.current.TID && (e.job == nil || e.job == c)
}

// One last, single-use check after the Mod inspected the target. For slash
// commands only the matching record in the fresh menu can be dispatched.
func (b *bridge) armComposer(e *engine, v event) any {
	c := e.job
	if e.prediction != nil && e.prediction.Key == v.Key {
		c = e.prediction
	}
	if c == nil || !c.taken || c.Key != v.Key || !b.currentComposer(e, c) || c.composer.armed {
		return nil
	}
	if c.Op == "predict" {
		c.composer.armed = true
		return map[string]bool{"armed": true}
	}
	menu, ok := commandMenu(c.ID, e, v.CommandList)
	if !ok {
		return nil
	}
	for _, item := range menu.Items {
		if item.ID == c.composer.id && (item.Args || c.Text == "") {
			c.composer.armed = true
			c.composer.selected = item.Name
			return map[string]any{"armed": true, "name": item.Name}
		}
	}
	return nil
}

func (b *bridge) commandAccepted(e *engine, c *command, r *commandReceipt) bool {
	if r == nil || !c.composer.armed || c.composer.selected != r.Name || c.composer.epoch != e.startEpoch ||
		b.live(c.ID) != e || c.composer.ctx.Err() != nil {
		return false
	}
	if r.TID != "" {
		return r.Text == "" && r.Name != "context" && r.Name != "compact" && r.TID != c.TID && r.TID == e.current.TID && r.TID != "idle"
	}
	return r.Text != "" && b.currentComposer(e, c)
}

// A fork can run for seconds. It owns neither the ordinary send/stop slot
// nor the history reader. A new turn invalidates its result on both sides.
func (b *bridge) Predict(ctx context.Context, q session.Predict) (session.Prediction, error) {
	if !q.Valid() {
		return session.Prediction{}, errInactive
	}
	ctx, cancel := context.WithTimeout(ctx, composerTimeout)
	defer cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.composerTarget(q.SessionID, q.Project, true)
	if e == nil || e.job != nil || e.prediction != nil || e.current.TID != q.TurnID || ctx.Err() != nil {
		return session.Prediction{}, errInactive
	}
	if worker := b.cli.running[q.SessionID]; worker != nil {
		worker.used = time.Now()
	}
	c := &command{Op: "predict", ID: q.SessionID, SID: e.sid, Project: q.Project, TID: q.TurnID,
		Key: uuid.NewString(), reply: make(chan event, 1), composer: &composerDispatch{ctx: ctx, epoch: e.startEpoch}}
	e.prediction = c
	b.mu.Unlock()
	var v event
	select {
	case <-ctx.Done():
	case v = <-c.reply:
	}
	b.mu.Lock()
	if e.prediction == c {
		e.prediction = nil
	}
	p := v.Prediction
	if !v.OK || v.Key != c.Key || p == nil || !p.Valid() || strings.HasPrefix(p.Text, "!") || p.SessionID != c.ID || p.Project != c.Project ||
		p.TurnID != c.TID || !b.currentComposer(e, c) {
		return session.Prediction{}, errInactive
	}
	return *p, nil
}
