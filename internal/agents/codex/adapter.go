// Package codex connects to an explicitly shared local Codex App Server.
// Dock management checks app identity and child process names, never credentials or session files.
package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol/session"
)

var errUnavailable = errors.New("Codex App Server unavailable or operation outside authorized project")

type Adapter struct {
	DiscoverProjects                               bool
	DynamicDirectories                             bool
	SessionReadRoot, SessionWriteRoot              string
	PersistentApprovals, OutsideSandbox            bool
	CommandFileRoot                                string
	NetworkApprovals                               bool
	Env                                            agents.LaunchEnv
	Home, Socket, WriteRoot, EditRoot, GeneralDir  string
	Reopen                                         bool
	Projects                                       []string
	NativeCreate, Redact, Commands, StopAll        bool
	PermissionSwitch, FullAccess, SessionApprovals bool
	mu                                             sync.Mutex
	live                                           *client
}
type project struct {
	ID, Name, Dir, Native string
	multi, requireID      bool
	// An existing thread's host-reported cwd is not a project registration.
	detached     bool
	worktreeRoot string
	relation     *threadRelation
}
type settings struct {
	attached func() bool // Runtime-only Desktop liveness guard. Never persisted.
	// Private Tapit metadata. Never supplied by an App Server or phone.
	worktreeDir                       string
	DiscoverProjects                  bool   `json:",omitempty"`
	DynamicDirectories                bool   `json:",omitempty"`
	SessionReadIdentity               string `json:",omitempty"`
	SessionWriteIdentity              string `json:",omitempty"`
	SessionReadRoot                   string `json:",omitempty"`
	SessionWriteRoot                  string `json:",omitempty"`
	PersistentApprovals               bool   `json:",omitempty"`
	OutsideSandbox                    bool   `json:",omitempty"`
	CommandFileRoot                   string `json:",omitempty"`
	NetworkApprovals                  bool   `json:",omitempty"`
	PermissionSwitch                  bool   `json:",omitempty"`
	FullAccess                        bool   `json:",omitempty"`
	SessionApprovals                  bool   `json:",omitempty"`
	EditRoot                          string `json:",omitempty"`
	Managed                           bool   `json:",omitempty"`
	Generation, Socket, WriteRoot     string
	Create, Redact, Commands, StopAll bool
	Projects                          []project
}

func New() agents.Adapter     { return &Adapter{} }
func (*Adapter) Name() string { return "codex" }
func (*Adapter) Detect() agents.Detection {
	path, e := exec.LookPath("codex")
	return agents.Detection{Name: "codex", Executable: "codex", Integration: "app-server", Implemented: true, Found: e == nil, Path: path}
}

// Keep the installation visible on paired devices while Desktop is closed.
// An offline hint never supplies projects, permissions, or a previous quota.
func (a *Adapter) Configured() bool {
	if a.Home == "" {
		return false
	}
	_, err := a.config()
	return err == nil
}

func (a *Adapter) path() string { return filepath.Join(a.Home, "codex.json") }
func (a *Adapter) config() (settings, error) {
	var s settings
	data, err := os.ReadFile(a.path())
	if err != nil || json.Unmarshal(data, &s) != nil || !filepath.IsAbs(s.Socket) || s.Generation == "" || (!s.DiscoverProjects && len(s.Projects) == 0) {
		return s, errUnavailable
	}
	s.worktreeDir = filepath.Join(a.Home, "codex-worktrees-"+uuid.NewSHA1(uuid.NameSpaceURL, []byte(s.Generation)).String())
	return s, nil
}
func directory(name string) (string, error) {
	if !filepath.IsAbs(name) {
		return "", errors.New("Codex requires absolute project paths")
	}
	dir, err := filepath.EvalSymlinks(name)
	if err != nil || filepath.Dir(dir) == dir {
		return "", errUnavailable
	}
	if s, err := os.Stat(dir); err != nil || !s.IsDir() {
		return "", errUnavailable
	}
	return dir, nil
}
func (s settings) byID(id string) (project, bool) {
	for _, p := range s.Projects {
		if p.ID == id {
			return p, true
		}
	}
	return project{}, false
}
func (a *Adapter) Install(ctx context.Context) error {
	if a.Home == "" {
		return agents.ErrNotImplemented
	}
	if err := a.Env.Validate(); err != nil {
		return err
	}
	managed := a.Socket == ""
	if !managed && len(a.Env) != 0 {
		return errors.New("--env cannot be applied to an external --socket")
	}
	if a.Reopen {
		return errors.New("quit Codex Desktop yourself before connecting; automatic reopening is no longer supported")
	}
	if a.CommandFileRoot != "" && len(a.Projects) == 0 && !a.DiscoverProjects {
		return errors.New("--command-file-root requires an explicit --project")
	}
	if (a.SessionReadRoot != "" || a.SessionWriteRoot != "") && len(a.Projects) == 0 {
		return errors.New("directory approvals require an explicit --project")
	}
	if len(a.Projects) == 0 && a.GeneralDir == "" {
		a.DiscoverProjects = true
	}
	s, err := a.plan()
	if err != nil {
		return err
	}
	if current, err := a.config(); err == nil {
		if !sameScope(current, s) {
			return errors.New("Codex already connected with different projects or options; disconnect before changing them")
		}
		if managed {
			return resumeDock(ctx, a, current)
		}
		client, err := dial(ctx, current)
		if err != nil {
			return err
		}
		client.shutdown()
		return nil
	}
	if _, err := os.Lstat(a.path()); !os.IsNotExist(err) {
		return errors.New("Codex registration is already present or unreadable")
	}
	if managed {
		return installDock(ctx, a, s)
	}
	return a.register(ctx, s)
}
func sameScope(a, b settings) bool {
	if a.DiscoverProjects != b.DiscoverProjects || a.DynamicDirectories != b.DynamicDirectories || a.SessionReadRoot != b.SessionReadRoot || a.SessionWriteRoot != b.SessionWriteRoot ||
		a.SessionReadIdentity != b.SessionReadIdentity || a.SessionWriteIdentity != b.SessionWriteIdentity ||
		a.PersistentApprovals != b.PersistentApprovals || a.OutsideSandbox != b.OutsideSandbox ||
		a.NetworkApprovals != b.NetworkApprovals || a.PermissionSwitch != b.PermissionSwitch || a.FullAccess != b.FullAccess ||
		a.Managed != b.Managed || a.Socket != b.Socket || a.WriteRoot != b.WriteRoot || a.EditRoot != b.EditRoot || a.CommandFileRoot != b.CommandFileRoot ||
		a.Create != b.Create || a.StopAll != b.StopAll || a.Redact != b.Redact || a.Commands != b.Commands ||
		a.SessionApprovals != b.SessionApprovals || len(a.Projects) != len(b.Projects) {
		return false
	}
	for _, p := range a.Projects {
		found := false
		for _, q := range b.Projects {
			if p.Dir == q.Dir && p.general() == q.general() {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
func (a *Adapter) plan() (settings, error) {
	if (a.PersistentApprovals || a.OutsideSandbox) && !a.Commands {
		return settings{}, errors.New("--allow-persistent-approvals and --outside-sandbox-approval require --command-approval")
	}
	if a.FullAccess && !a.PermissionSwitch {
		return settings{}, errors.New("--allow-full-access requires --permission-switch")
	}
	if a.SessionApprovals && !a.Commands && !a.NetworkApprovals {
		return settings{}, errors.New("--allow-session-approvals requires --command-approval or --network-approval")
	}
	sock := a.Socket
	if sock == "" {
		sock = DefaultSocket(a.Home)
	}
	count := len(a.Projects)
	if a.GeneralDir != "" {
		count++
	}
	if a.DiscoverProjects && len(a.Projects) > 0 {
		return settings{}, errors.New("use either Codex project discovery or an explicit project list")
	}
	if (count < 1 && !a.DiscoverProjects) || !filepath.IsAbs(sock) {
		return settings{}, errors.New("select at least one absolute project directory")
	}
	s := settings{
		DiscoverProjects:    a.DiscoverProjects,
		DynamicDirectories:  a.DynamicDirectories,
		PersistentApprovals: a.PersistentApprovals, OutsideSandbox: a.OutsideSandbox,
		Generation: uuid.NewString(), Managed: a.Socket == "", Socket: sock,
		NetworkApprovals: a.NetworkApprovals, Create: a.NativeCreate, Redact: a.Redact, Commands: a.Commands, StopAll: a.StopAll,
		PermissionSwitch: a.PermissionSwitch, FullAccess: a.FullAccess, SessionApprovals: a.SessionApprovals,
	}
	seen := map[string]bool{}
	for _, name := range a.Projects {
		d, err := directory(name)
		if err != nil {
			return settings{}, err
		}
		if seen[d] {
			return settings{}, errors.New("duplicate Codex project")
		}
		seen[d] = true
		s.Projects = append(s.Projects, project{ID: uuid.NewString(), Name: filepath.Base(d), Dir: d})
	}
	if a.SessionReadRoot != "" {
		d, id := scopedRoot(a.SessionReadRoot, s.Projects)
		if id == "" {
			return settings{}, errors.New("--session-read-root must name a directory in an explicit project")
		}
		s.SessionReadRoot, s.SessionReadIdentity = d, id
	}
	if a.SessionWriteRoot != "" {
		d, id := scopedRoot(a.SessionWriteRoot, s.Projects)
		if id == "" {
			return settings{}, errors.New("--session-write-root must name a directory in an explicit project")
		}
		s.SessionWriteRoot, s.SessionWriteIdentity = d, id
	}
	// In discovery mode a per-file approval root is just a filter on
	// current native project bindings, never an extra project registration.
	if a.WriteRoot != "" {
		d, err := directory(a.WriteRoot)
		if err != nil || (!seen[d] && !(a.DiscoverProjects && a.GeneralDir == "")) {
			return settings{}, errors.New("--write-root must match an authorized Codex project")
		}
		s.WriteRoot = d
	}
	if a.EditRoot != "" {
		d, err := directory(a.EditRoot)
		if err != nil || (!seen[d] && !(a.DiscoverProjects && a.GeneralDir == "")) {
			return settings{}, errors.New("--edit-root must match an authorized Codex project")
		}
		s.EditRoot = d
	}
	if a.CommandFileRoot != "" {
		d, err := directory(a.CommandFileRoot)
		if err != nil || (!seen[d] && !(a.DiscoverProjects && a.GeneralDir == "")) || !a.Commands {
			return settings{}, errors.New("--command-file-root requires --command-approval and must match an explicit --project")
		}
		s.CommandFileRoot = d
	}
	if a.GeneralDir != "" {
		d, err := directory(a.GeneralDir)
		if err != nil {
			return settings{}, err
		}
		info, e := os.Stat(d)
		if e != nil {
			return settings{}, errUnavailable
		}
		for named := range seen {
			other, e := os.Stat(named)
			if e != nil || os.SameFile(info, other) {
				return settings{}, errors.New("general directory cannot also be a Codex project")
			}
		}
		if err = agents.ValidateGeneralDir(d, a.Home); err != nil {
			return settings{}, err
		}
		s.Projects = append(s.Projects, project{ID: session.GeneralProject, Name: "普通对话", Dir: d})
	}
	return s, nil
}

func (p project) general() bool { return p.ID == session.GeneralProject }

// A named project needs a native ID. The dedicated general root must have none.
func (p project) creatable() bool {
	if p.detached || p.Dir == "" {
		return false
	}
	if p.general() {
		return p.Native == ""
	}
	return p.Native != ""
}

func (a *Adapter) connect(ctx context.Context, s settings) (*client, error) {
	if s.Managed {
		return openManaged(ctx, a.Home, s)
	}
	return dial(ctx, s)
}

// A named project needs a native ID. The dedicated general root must have none.
func (a *Adapter) register(ctx context.Context, s settings) error {
	c, err := a.connect(ctx, s)
	if err != nil {
		return err
	}
	defer c.shutdown()
	if s.DiscoverProjects {
		if _, err := c.projectScope(ctx); err != nil {
			return err
		}
	}
	for i, p := range s.Projects {
		native, err := c.lookup(ctx, p.Dir)
		if err != nil {
			return err
		}
		if p.general() {
			if native.ID != "" {
				return errors.New("choose a general directory that is not a named Codex project")
			}
			continue
		}
		if native.ID != "" {
			p.Native = native.ID
			if !s.Redact && native.Name != "" {
				p.Name = native.Name
			}
		}
		if s.Create && p.Native == "" {
			return fmt.Errorf("Codex has no native project for %q; omit --project to discover all Desktop projects", p.Dir)
		}
		if p.Native == "" {
			rows, err := c.threads(ctx, p, "")
			if err != nil || len(rows) == 0 {
				return errors.New("no local Codex sessions for this directory")
			}
		}
		s.Projects[i] = p
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(a.path(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("cannot activate Codex (already connected?)")
	}
	_, err = f.Write(raw)
	err = errors.Join(err, f.Close())
	if err != nil {
		_ = os.Remove(a.path())
	}
	return err
}
func (a *Adapter) Uninstall(ctx context.Context) error {
	if a.Home == "" {
		return agents.ErrNotImplemented
	}
	s, err := a.config()
	if err != nil {
		return err
	}
	a.Shutdown()
	if s.Managed {
		return removeDock(ctx, a, s)
	}
	return os.Remove(a.path())
}
func (a *Adapter) Shutdown() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live != nil {
		a.live.shutdown()
		a.live = nil
	}
}
func (a *Adapter) Open(ctx context.Context) (agents.Runtime, error) {
	if a.Home == "" {
		return nil, agents.ErrNotImplemented
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, err := a.config()
	if a.live != nil && (err != nil || s.Generation != a.live.cfg.Generation || !a.live.connected()) {
		a.live.shutdown()
		a.live = nil
	}
	if err != nil {
		return nil, err
	}
	if a.live == nil {
		c, err := a.connect(ctx, s)
		if err != nil {
			return nil, err
		}
		a.live = c
	}
	return a.live, nil
}
func (c *client) Close() error { return nil }
func (c *client) Capabilities() []string {
	caps := []string{"session.list", "session.history", "session.process", "session.replies", "session.reply-key", "session.read", "message.send", "message.steer", "message.model", "message.effort", "session.stop", "session.continue"}
	caps = append(caps, "session.step", "session.context", "session.changes", "session.panel", "session.prompt-suggestion")
	if c.management {
		caps = append(caps, "session.commands")
		if c.cfg.Create {
			caps = append(caps, "session.commands.side")
		}
	}
	if c.cfg.Create && c.cfg.worktreeDir != "" {
		caps = append(caps, "session.worktree")
	}
	caps = append(caps, "permission.read", "question.answer", "model.read", "model.set", "model.fast")
	if c.cfg.PermissionSwitch {
		caps = append(caps, "permission.set")
	}
	if c.cfg.StopAll {
		caps = append(caps, "session.stop.all")
	}
	if c.cfg.Create {
		caps = append(caps, "session.start")
		if c.cfg.PermissionSwitch {
			caps = append(caps, "permission.start")
		}
	}
	if c.management {
		caps = append(caps, "session.archive", "session.delete", "session.rename")
	}
	if c.cfg.NetworkApprovals {
		caps = append(caps, "approval.network")
	}
	if c.cfg.Commands && c.cfg.CommandFileRoot != "" {
		caps = append(caps, "approval.command-file")
	}
	if c.cfg.hasApprovalScopes() {
		caps = append(caps, "approval.scopes")
	}
	if c.cfg.WriteRoot != "" || c.cfg.EditRoot != "" || c.cfg.Commands || c.cfg.NetworkApprovals || c.cfg.hasApprovalScopes() {
		caps = append(caps, "approval.decision")
	}
	return caps
}

// Codex and AGY both issue UUIDs. A prefix keeps their namespaces separate.
const prefix = "codex:"

func nativeID(id string) string {
	raw, ok := strings.CutPrefix(id, prefix)
	if !ok || len(raw) != 36 || uuid.Validate(raw) != nil {
		return ""
	}
	return raw
}
