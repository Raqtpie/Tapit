// Package agy bridges a selected Antigravity App conversation or local Desktop projects.
package agy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/internal/localipc"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

var ErrUnavailable = errors.New("AGY plugin unavailable or operation not permitted")

type Adapter struct {
	DynamicDirectories   bool
	DiscoverProjects     bool
	Projects             []string
	General              bool
	Redact, NativeCreate bool
	Home                 string
	Session              string
	WriteRoot            string
	SessionReadRoot      string
	SessionWriteRoot     string
	EditRoot             string
	CommandRoot          string
	NativeCommand        bool
	SessionApprovals     bool
	PersistentApprovals  bool
	OutsideSandbox       bool
	NativeStop           bool
	StopAll              bool
	PermissionSwitch     bool
}

func New() agents.Adapter { return &Adapter{} }

func (*Adapter) Name() string { return "agy" }

func (*Adapter) Detect() agents.Detection {
	d := (agents.Scaffold{ID: "agy", Executable: "agy", Integration: "plugin"}).Detect()
	d.Implemented = true
	return d
}

func (a *Adapter) root() string { return filepath.Join(a.Home, "agy") }

type Client struct {
	WorktreeEnabled                                            bool
	PersistentRead                                             bool
	DynamicRead, DynamicWrite                                  bool
	Version                                                    string
	ProjectCount                                               int
	socket                                                     string
	sessionID                                                  string
	usageSource                                                string
	StopEnabled, WriteEnabled, CreateEnabled                   bool
	CommandsEnabled, StopAllEnabled                            bool
	NativeCommandEnabled                                       bool
	CommandProject                                             string
	SessionApprovals                                           bool
	OutsideSandbox                                             bool
	SessionReadRoot                                            string
	SessionWriteRoot                                           string
	EditEnabled                                                bool
	HookPending                                                bool
	ReadCommands                                               bool
	QuestionsEnabled                                           bool
	ReadModels                                                 bool
	ReadSteps, ReadContext, ReadChanges                        bool
	ReadPanel                                                  bool
	GuideBound                                                 bool
	ReadPresets, SwitchPresets, PresetOrigin                   bool
	StartPresets, ArchiveEnabled, DeleteEnabled, RenameEnabled bool
}

type reply struct {
	Check *worktreeCheck `json:"verify_worktree"`
	OK    bool           `json:"ok"`
	Error string         `json:"error"`
	Data  struct {
		session.Info
		UsageSource      string                   `json:"usage_source"`
		Usage            *device.Usage            `json:"usage"`
		ReadWorktree     bool                     `json:"read_worktree"`
		WorktreeRoot     *worktreeRoot            `json:"worktree_root"`
		ArtifactVisible  bool                     `json:"artifact_visible"`
		SteerBound       bool                     `json:"steer_bound"`
		Steered          bool                     `json:"steered"`
		Phase            string                   `json:"phase"`
		NotSubmitted     bool                     `json:"not_submitted"`
		ReadSteps        bool                     `json:"read_steps"`
		ReadPanel        bool                     `json:"read_panel"`
		Panel            *session.Panel           `json:"panel"`
		ReadContext      bool                     `json:"read_context"`
		ReadChanges      bool                     `json:"read_changes"`
		Timeline         *protocol.SessionSteps   `json:"timeline"`
		Context          *protocol.SessionContext `json:"context"`
		Workspace        *workspaceBinding        `json:"workspace"`
		DynamicRead      bool                     `json:"dynamic_read"`
		DynamicWrite     bool                     `json:"dynamic_write"`
		Unavailable      bool                     `json:"unavailable"`
		PresetOrigin     bool                     `json:"preset_origin"`
		ReadPresets      bool                     `json:"read_presets"`
		SwitchPresets    bool                     `json:"switch_presets"`
		StartPresets     bool                     `json:"start_presets"`
		Rename           bool                     `json:"rename"`
		Archive          bool                     `json:"archive"`
		Delete           bool                     `json:"delete"`
		Managed          bool                     `json:"managed"`
		Preset           *permission.Snapshot     `json:"preset"`
		ReadModels       bool                     `json:"read_models"`
		Selection        *model.Snapshot          `json:"selection"`
		Version          string                   `json:"version"`
		ProjectCount     int                      `json:"project_count"`
		Create           bool                     `json:"create"`
		Created          *session.Info            `json:"created"`
		Snapshot         *session.Snapshot        `json:"snapshot"`
		Page             *session.Page            `json:"page"`
		InputImages      []imageHeader            `json:"input_images"`
		Stop             bool                     `json:"stop"`
		Write            bool                     `json:"write"`
		Edit             bool                     `json:"edit"`
		Commands         bool                     `json:"commands"`
		NativeCommand    bool                     `json:"native_command"`
		CommandProject   string                   `json:"command_project"`
		SessionApprovals bool                     `json:"session_approvals"`
		PersistentRead   bool                     `json:"persistent_read"`
		OutsideSandbox   bool                     `json:"outside_sandbox"`
		SessionReadRoot  string                   `json:"session_read_root"`
		SessionWriteRoot string                   `json:"session_write_root"`
		StopAll          bool                     `json:"stop_all"`
		Busy             bool                     `json:"busy"`
		HookPending      bool                     `json:"hook_pending"`
		ReadCommands     bool                     `json:"read_commands"`
		CommandList      *session.Commands        `json:"command_list"`
		CommandResult    *session.CommandResult   `json:"command_result"`
		Questions        bool                     `json:"questions"`
		Question         *question.Request        `json:"question"`
		Approval         *approval.Request        `json:"approval"`
		Delta            *message.Delta           `json:"delta"`
	} `json:"data"`
}

func (c *Client) call(ctx context.Context, op string, body any) (reply, error) {
	return c.exchange(ctx, op, body, nil)
}

func (c *Client) exchange(ctx context.Context, op string, body any, verify func(worktreeCheck) error) (reply, error) {
	var v reply
	dialCtx, cancel := context.WithTimeout(ctx, time.Second)
	conn, err := localipc.DialContext(dialCtx, c.socket)
	cancel()
	if err != nil {
		return v, bridgeError(ctx, err)
	}
	defer conn.Close()
	quit := context.AfterFunc(ctx, func() { conn.Close() })
	defer quit()
	deadline := time.Now().Add(callBudget(op))
	if err := conn.SetDeadline(deadline); err != nil {
		return v, bridgeError(ctx, err)
	}
	if err = json.NewEncoder(conn).Encode(map[string]any{"op": op, "body": body}); err != nil {
		return v, bridgeError(ctx, err)
	}
	decoder := json.NewDecoder(io.LimitReader(conn, 256<<10))
	for {
		if err = decoder.Decode(&v); err != nil {
			// A partial reply cannot establish that a submission never happened.
			return reply{}, bridgeError(ctx, err)
		}
		if v.Check == nil {
			break
		}
		// This exchange exists only on the private Link connection. No paths
		// or verification messages are accepted from the paired device.
		if verify == nil || v.OK || v.Error != "" || ctx.Err() != nil {
			return reply{}, ErrUnavailable
		}
		if err := verify(*v.Check); err != nil {
			// Closing here races Link's release of the per-project start lock.
			// Refuse this step explicitly and drain exactly one terminal frame.
			// A missing or malformed receipt can never override local rejection.
			var refused reply
			if time.Until(deadline) > 2*time.Second {
				deadline = time.Now().Add(2 * time.Second)
			}
			if ctx.Err() == nil && conn.SetDeadline(deadline) == nil &&
				json.NewEncoder(conn).Encode(map[string]bool{"verified": false}) == nil &&
				decoder.Decode(&refused) == nil && !refused.OK && refused.Check == nil &&
				refused.Error == "worktree_unverified" && refused.Data.Created == nil {
				return refused, err
			}
			return reply{}, err
		}
		if ctx.Err() != nil {
			return reply{}, ErrUnavailable
		}
		if err := json.NewEncoder(conn).Encode(map[string]string{"verified": v.Check.Phase}); err != nil {
			return reply{}, bridgeError(ctx, err)
		}
		v = reply{}
	}
	if !v.OK {
		if op == "send" && v.Data.Busy {
			return v, agents.ErrTurnBusy
		}
		if _, valid := failureDescriptions[v.Error]; valid {
			return v, &LinkError{Code: v.Error}
		}
		return v, ErrUnavailable
	}
	if len(v.Data.InputImages) != 0 {
		if op != "history" || v.Data.Page == nil {
			return reply{}, ErrUnavailable
		}
		if err := readImages(io.MultiReader(decoder.Buffered(), conn), v.Data.Page, v.Data.InputImages); err != nil {
			return reply{}, bridgeError(ctx, err)
		}
	}
	return v, nil
}

func (a *Adapter) Open(ctx context.Context) (agents.Runtime, error) {
	if a.Home == "" {
		return nil, agents.ErrNotImplemented
	}
	id, err := os.ReadFile(filepath.Join(a.root(), "enabled"))
	if err != nil {
		return nil, ErrUnavailable
	}
	c := &Client{socket: filepath.Join(a.root(), "bridge.sock"), sessionID: string(id)}
	r, err := c.call(ctx, "capabilities", nil)
	if err != nil {
		return nil, err
	}
	if r.Data.ID != c.sessionID {
		return nil, ErrUnavailable
	}
	c.Version = r.Data.Version
	if len(r.Data.UsageSource) == 36 && uuid.Validate(r.Data.UsageSource) == nil {
		c.usageSource = r.Data.UsageSource
	}
	c.ProjectCount = r.Data.ProjectCount
	c.DynamicRead, c.DynamicWrite = r.Data.DynamicRead, r.Data.DynamicWrite
	c.CreateEnabled = r.Data.Create
	c.WorktreeEnabled = c.CreateEnabled && c.sessionID == "projects" && r.Data.ReadWorktree
	c.StopEnabled = r.Data.Stop
	c.StopAllEnabled = c.StopEnabled && r.Data.StopAll
	c.HookPending = r.Data.HookPending
	c.WriteEnabled = r.Data.Write
	c.EditEnabled = r.Data.Edit
	c.CommandsEnabled = r.Data.Commands
	c.NativeCommandEnabled = r.Data.Commands && r.Data.NativeCommand
	if c.NativeCommandEnabled && r.Data.CommandProject != "" {
		c.CommandProject = r.Data.CommandProject
		c.SessionApprovals = r.Data.SessionApprovals
		c.OutsideSandbox = r.Data.OutsideSandbox
	}
	if literalSessionDirectory(r.Data.SessionReadRoot) {
		c.SessionReadRoot = r.Data.SessionReadRoot
		c.PersistentRead = r.Data.PersistentRead && !c.DynamicRead
	}
	if literalSessionDirectory(r.Data.SessionWriteRoot) {
		c.SessionWriteRoot = r.Data.SessionWriteRoot
	}
	c.ReadCommands = r.Data.ReadCommands
	c.QuestionsEnabled = r.Data.Questions
	c.GuideBound = r.Data.SteerBound
	c.ReadSteps = r.Data.ReadSteps
	c.ReadPanel = r.Data.ReadPanel
	c.ReadContext = r.Data.ReadContext
	c.ReadChanges = r.Data.ReadChanges && c.sessionID == "projects"
	c.ReadModels = r.Data.ReadModels
	c.ReadPresets = r.Data.ReadPresets
	c.PresetOrigin = c.ReadPresets && r.Data.PresetOrigin
	c.SwitchPresets = c.ReadPresets && r.Data.SwitchPresets
	c.StartPresets = c.CreateEnabled && c.SwitchPresets && r.Data.StartPresets
	c.RenameEnabled = r.Data.Rename
	c.ArchiveEnabled, c.DeleteEnabled = r.Data.Archive, r.Data.Delete
	return c, nil
}

func (c *Client) Capabilities() []string {
	v := []string{"session.list", "session.history", "session.process", "message.model", "message.effort", "session.read", "message.send", "session.continue"}
	if c.GuideBound {
		v = append(v, "message.steer")
	}
	if c.ReadPanel {
		v = append(v, "session.panel")
	}
	if c.ReadCommands {
		v = append(v, "session.commands")
	}
	if c.WorktreeEnabled && c.CreateEnabled && c.sessionID == "projects" {
		v = append(v, "session.worktree")
	}
	if c.ReadSteps {
		v = append(v, "session.step")
	}
	if c.ReadContext {
		v = append(v, "session.context")
	}
	if c.ReadChanges {
		v = append(v, "session.changes")
	}
	if c.ReadModels {
		v = append(v, "model.read")
		if c.CreateEnabled {
			v = append(v, "message.start-default")
		}
	}
	if c.ReadPresets {
		v = append(v, "permission.read")
	}
	if c.PresetOrigin {
		v = append(v, "permission.origin")
	}
	if c.SwitchPresets {
		v = append(v, "permission.set")
	}
	if c.CreateEnabled {
		v = append(v, "session.start")
		if c.StartPresets && c.SwitchPresets {
			v = append(v, "permission.start")
		}
	}
	if c.RenameEnabled {
		v = append(v, "session.rename")
	}
	if c.ArchiveEnabled {
		v = append(v, "session.archive")
	}
	if c.DeleteEnabled {
		v = append(v, "session.delete")
	}
	if c.StopEnabled {
		v = append(v, "session.stop")
		if c.StopAllEnabled {
			v = append(v, "session.stop.all")
		}
	}
	if c.canApprove() {
		v = append(v, "approval.decision")
	}
	if c.approvalScopes() {
		v = append(v, "approval.scopes")
	}
	if c.DynamicRead {
		v = append(v, "approval.read-parents")
	}
	if c.DynamicWrite {
		v = append(v, "approval.write-parents")
	}
	if c.QuestionsEnabled {
		v = append(v, "question.answer")
	}
	return v
}

func (c *Client) List(ctx context.Context, v session.List) (session.Snapshot, error) {
	out := session.Snapshot{Agent: "agy", Sessions: []session.Info{}}
	if v.Agent != "agy" {
		return out, ErrUnavailable
	}
	v.IncludeStartDefault = v.IncludeStartDefault && c.ReadModels && c.CreateEnabled && v.Offset == 0
	r, err := c.call(ctx, "list", v)
	if err != nil {
		return out, err
	}
	if r.Data.Snapshot == nil || r.Data.Snapshot.Agent != "agy" || !r.Data.Snapshot.Valid() {
		return out, ErrUnavailable
	}
	if !v.IncludeStartDefault {
		r.Data.Snapshot.StartDefault = nil
	}
	for i := range r.Data.Snapshot.Projects {
		project := &r.Data.Snapshot.Projects[i]
		if !c.CreateEnabled || !c.SwitchPresets || !c.StartPresets || !project.CanCreate {
			project.StartPermissions = nil
		}
	}
	for i := range r.Data.Snapshot.Sessions {
		row := &r.Data.Snapshot.Sessions[i]
		if !c.allowed(row.ID) || (v.Project != "" && row.Project != v.Project) {
			return out, ErrUnavailable
		}
		row.CanArchive = row.CanArchive && c.ArchiveEnabled
		row.CanDelete = row.CanDelete && c.DeleteEnabled
		row.CanRename = row.CanRename && c.RenameEnabled
	}
	return *r.Data.Snapshot, nil
}

func (c *Client) allowed(id string) bool {
	// Project-mode membership is checked in the sidecar against the current
	// desktop index before reading any transcript or executing an operation.
	return id != "" && (id == c.sessionID || c.sessionID == "projects")
}

// ModelSettings exposes the choice restored by AGY. Per-message choices stay
// local to the phone until the next send; this adapter has no model.set.
func (c *Client) ModelSettings(ctx context.Context, q model.Read) (model.Snapshot, error) {
	if !c.ReadModels || !q.Valid() || !c.allowed(q.SessionID) {
		return model.Snapshot{}, ErrUnavailable
	}
	r, err := c.call(ctx, q.Kind(), q)
	s := r.Data.Selection
	if err != nil {
		return model.Snapshot{}, err
	}
	if s == nil || s.SessionID != q.SessionID || !s.Valid() || s.Model == "" ||
		s.Writable || s.Revision != "" || s.Models != nil {
		return model.Snapshot{}, ErrUnavailable
	}
	return *s, nil
}

func (c *Client) History(ctx context.Context, h session.History) (session.Page, error) {
	if !c.allowed(h.SessionID) || !h.Valid() {
		return session.Page{}, ErrUnavailable
	}
	r, err := c.call(ctx, "history", struct {
		session.History
		Images  bool `json:"include_input_images"`
		Process bool `json:"include_process,omitempty"`
	}{h, true, h.IncludeProcess})
	if err != nil {
		return session.Page{}, err
	}
	if r.Data.Page == nil || r.Data.Page.SessionID != h.SessionID || !r.Data.Page.Valid() {
		return session.Page{}, ErrUnavailable
	}
	return *r.Data.Page, nil
}

func (c *Client) Read(ctx context.Context, v session.Read) (protocol.Payload, error) {
	if !c.allowed(v.SessionID) {
		return nil, ErrUnavailable
	}
	v.IncludeApprovalScopes = v.IncludeApprovalScopes && v.IncludeHostLifetime && c.approvalScopes()
	// Only expose a host-owned command through the separately granted native path.
	body := struct {
		session.Read
		IncludeNativeCommand bool `json:"include_native_command,omitempty"`
	}{v, c.NativeCommandEnabled && v.IncludeHostLifetime}
	r, err := c.call(ctx, "read", body)
	if err != nil {
		return nil, err
	}
	return c.readPayload(v, r)
}

func (c *Client) readPayload(v session.Read, r reply) (protocol.Payload, error) {
	if q := r.Data.Question; q != nil {
		if !c.QuestionsEnabled || !v.IncludeQuestion || q.SessionID != v.SessionID || !q.Valid() ||
			r.Data.Approval != nil || r.Data.Delta != nil {
			return nil, ErrUnavailable
		}
		return q, nil
	}
	if p := r.Data.Approval; p != nil {
		if p.SessionID != v.SessionID || !p.Valid() || !p.ActiveAt(time.Now().UnixMilli()) ||
			!p.HostManaged || !v.IncludeHostLifetime || r.Data.Delta != nil {
			return nil, ErrUnavailable
		}
		d := p.Details
		if d == nil || d.Negative != "decline" {
			return nil, ErrUnavailable
		}
		if d.Scoped() {
			if !v.IncludeApprovalScopes || !c.scopedOffer(*d) {
				return nil, ErrUnavailable
			}
			return p, nil
		}
		if d.SessionDirectory != "" || d.AllowSession {
			return nil, ErrUnavailable
		}
		if c.CommandsEnabled && c.NativeCommandEnabled && d.Operation == "command" &&
			d.Target == c.CommandProject && len(d.Content) <= 5000 ||
			c.EditEnabled && v.IncludeChanges && d.Operation == "replace" ||
			c.WriteEnabled && (d.Operation == "create" || d.Operation == "overwrite") {
			return p, nil
		}
		return nil, ErrUnavailable
	}
	if d := r.Data.Delta; d != nil && d.SessionID == v.SessionID && d.Valid() {
		return d, nil
	}
	return nil, ErrUnavailable
}

func (c *Client) Start(ctx context.Context, v session.Start) (session.Info, error) {
	if !c.CreateEnabled || v.Agent != "agy" || !v.Valid() || strings.TrimSpace(v.Text) == "" ||
		v.Permission != "" && (!c.StartPresets || !c.SwitchPresets || !desktopPreset(v.Permission)) {
		return session.Info{}, errors.Join(ErrUnavailable, agents.ErrStartNotDispatched)
	}
	if v.Worktree != nil {
		return c.startWorktree(ctx, v)
	}
	op := "start"
	if v.Permission != "" {
		// A Link downgrade during reconnect must never silently inherit instead.
		op = "start.preset"
	}
	r, err := c.call(ctx, op, v)
	if r.Data.NotSubmitted && r.Data.Created == nil {
		return session.Info{}, errors.Join(err, agents.ErrStartNotDispatched)
	}
	if err != nil {
		return session.Info{}, err
	}
	if r.Data.Created == nil || r.Data.Created.Project != v.Project || r.Data.Created.ID == "" {
		return session.Info{}, ErrUnavailable
	}
	return *r.Data.Created, nil
}

func (c *Client) Manage(ctx context.Context, q session.Manage) error {
	if !q.Valid() || !q.Confirmed || !c.allowed(q.SessionID) ||
		q.Action == "archive" && !c.ArchiveEnabled || q.Action == "delete" && !c.DeleteEnabled || q.Action == "rename" && !c.RenameEnabled {
		return ErrUnavailable
	}
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return err
	}
	if !r.Data.Managed || r.Data.ID != q.SessionID || r.Data.Project != q.Project {
		return ErrUnavailable
	}
	return nil
}

func (c *Client) command(ctx context.Context, id, op string, v any) error {
	if !c.allowed(id) {
		return ErrUnavailable
	}
	_, err := c.call(ctx, op, v)
	return err
}

func (c *Client) Send(ctx context.Context, v message.Send) error {
	if !v.Valid() {
		return ErrUnavailable
	}
	return c.command(ctx, v.SessionID, "send", v)
}

// Steer uses only a turn-bound invocation hook. Never send the text via
// agentapi, which addresses a conversation and can start a separate turn.
func (c *Client) Steer(ctx context.Context, q message.Steer) error {
	if !c.GuideBound || !q.Valid() || len(q.Attachments) != 0 || len(q.LocalImages) != 0 || !c.allowed(q.SessionID) || strings.HasPrefix(strings.TrimSpace(q.Text), "/") {
		return agents.ErrPromptNotSubmitted
	}
	r, err := c.call(ctx, q.Kind(), q)
	if err != nil {
		return err
	}
	if r.Data.NotSubmitted && !r.Data.Steered && r.Data.Phase == "" {
		return agents.ErrPromptNotSubmitted
	}
	if !r.Data.Steered || r.Data.NotSubmitted || r.Data.Phase != "PreInvocation" && r.Data.Phase != "PostInvocation" {
		return ErrUnavailable
	}
	return nil
}

func (c *Client) Stop(ctx context.Context, v session.Stop) error {
	if !c.StopEnabled || !v.Valid() || v.All && !c.StopAllEnabled {
		return ErrUnavailable
	}
	return c.command(ctx, v.SessionID, "stop", v)
}

func (c *Client) Continue(ctx context.Context, v session.Continue) error {
	if !v.Target.Valid() || v.TurnID == "idle" {
		return ErrUnavailable
	}
	return c.command(ctx, v.SessionID, "continue", v)
}

func (c *Client) Decide(ctx context.Context, v approval.Decision) error {
	if !v.Valid() || !c.allowed(v.SessionID) {
		return ErrUnavailable
	}
	if !c.canDecide(v.Choice) || v.DirectoryLevels > 0 && !c.DynamicRead && !c.DynamicWrite {
		return agents.ErrApprovalUnavailable
	}
	reply, err := c.call(ctx, "decide", v)
	if err == nil && reply.Data.Unavailable {
		return agents.ErrApprovalUnavailable
	}
	return err
}

func (c *Client) Answer(ctx context.Context, v question.Answer) error {
	if !c.QuestionsEnabled || !v.Valid() || !c.allowed(v.SessionID) {
		return agents.ErrQuestionUnavailable
	}
	// The worker owns the original options and rechecks the live host step
	// immediately before submission. A lost IPC reply has unknown delivery.
	r, err := c.call(ctx, v.Kind(), v)
	if err == nil && r.Data.Unavailable {
		return agents.ErrQuestionUnavailable
	}
	return err
}

func (c *Client) Close() error { return nil }
