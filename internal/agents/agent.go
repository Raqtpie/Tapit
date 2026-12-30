// Package agents is the common boundary between Tapit and a native coding agent.
package agents

import (
	"context"
	"errors"
	"fmt"
	"os/exec"

	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

var ErrNotImplemented = errors.New("agent integration is not implemented")

// The host may still be waiting for the user. This is neither a successful
// deletion nor a refusal, and must never trigger a second dispatch.
var ErrDeletePending = errors.New("desktop deletion has no final receipt yet")

// Only use these for a preflight refusal or an explicit negative host receipt.
// I/O errors and ambiguous replies keep their uncertain delivery semantics.
var (
	ErrQuestionUnavailable     = errors.New("question is no longer available")
	ErrTurnBusy                = errors.New("turn already active, message not submitted")
	ErrPromptNotSubmitted      = errors.New("host did not accept the prompt")
	ErrStartNotDispatched      = errors.New("session creation was not dispatched to the host")
	ErrContinuationUnavailable = errors.New("this continuation was not dispatched")
	ErrDesktopOffline          = errors.New("desktop application is not ready")
	ErrDesktopWaking           = errors.New("waiting for the desktop session to reconnect")
	ErrDesktopConfirmation     = errors.New("permission change pending confirmation by the desktop")
	ErrApprovalUnavailable     = errors.New("approval is no longer available")
)

type Detection struct {
	Name        string `json:"name"`
	Executable  string `json:"executable"`
	Found       bool   `json:"found"`
	Path        string `json:"path,omitempty"`
	Integration string `json:"integration"`
	Implemented bool   `json:"implemented"`
}

type Adapter interface {
	Name() string
	Detect() Detection
	Install(context.Context) error
	Uninstall(context.Context) error
	Open(context.Context) (Runtime, error)
}

// Runtime is the live connection to one adapter. Clients poll Read with a cursor.
// The daemon owns routing, idempotency and authorization.
type Runtime interface {
	History(context.Context, session.History) (session.Page, error)
	List(context.Context, session.List) (session.Snapshot, error)
	Start(context.Context, session.Start) (session.Info, error)
	Send(context.Context, message.Send) error
	Stop(context.Context, session.Stop) error
	Continue(context.Context, session.Continue) error
	Decide(context.Context, approval.Decision) error
	Read(context.Context, session.Read) (protocol.Payload, error)
	Close() error
}

// ConfiguredAdapter can report a local installation while its runtime is offline.
type ConfiguredAdapter interface {
	Configured() bool
}

// Optional runtime interfaces are independent. A host that can read a
// setting does not necessarily support writing it for the same conversation.
type CapabilityProvider interface {
	Capabilities() []string
}

// UsageProvider reports observed subscription or model limits for a live runtime.
// Return nil when unavailable. Calls may overlap ordinary session requests
// and must respect cancellation without waking a session.
type UsageProvider interface {
	Usage(context.Context) *device.Usage
}

// UsageSource opts a provider into sharing a short-lived observation across
// Open calls. Use an opaque runtime generation, never an account identifier.
// An empty or absent key requires a fresh observation on each hello.
type UsageSource interface {
	UsageSource() string
}

// WakeActivityReader lists activity for push notifications without opening
// sleeping sessions. A runtime may support this independently of WakeStatusReader.
type WakeActivityReader interface {
	WakeActivity(context.Context) ([]session.Info, error)
}

// WakeStatusReader observes the current turn without opening a conversation.
// A desktop-only prompt is informational and does not authorize a decision.
type WakeStatusReader interface {
	WakeStatus(context.Context, string) (turn string, ref approval.Ref, desktop bool, err error)
}

// SessionManager implements only the operations explicitly offered by the
// native host. Each mutation must recheck the target and current activity.
type SessionManager interface {
	Manage(context.Context, session.Manage) error
}

// TaskHandler resolves a host suggestion by its original identifier. The
// mobile device can choose an action but cannot supply a replacement prompt.
type TaskHandler interface {
	Task(context.Context, session.Task) error
}

type TurnSteerer interface {
	Steer(context.Context, message.Steer) error
}

// FileAuthority checks a specific assistant reference against the current host session.
type FileAuthority interface {
	MayReadFile(ctx context.Context, sessionID, path string) bool
}

type StepReader interface {
	Steps(context.Context, protocol.StepsRead) (protocol.SessionSteps, error)
}

type ContextReader interface {
	Context(context.Context, protocol.ContextRead) (protocol.SessionContext, error)
}

type ChangesReader interface {
	Changes(context.Context, protocol.ChangesRead) (protocol.SessionChanges, error)
}

// PanelReader exposes only independently authorized chat destinations.
type PanelReader interface {
	Panel(context.Context, session.PanelRead) (session.Panel, error)
}

// CommandHandler rechecks the target and the current command catalog on
// execution. A command ID is never an instruction to send raw prompt text.
type CommandHandler interface {
	Commands(context.Context, session.CommandsRead) (session.Commands, error)
	RunCommand(context.Context, session.RunCommand) (session.CommandResult, error)
}

// WorkspaceReader lists allowed bases. Start must independently verify the
// selected revision and the resulting worktree before submitting a prompt.
type WorkspaceReader interface {
	Workspace(context.Context, session.WorkspaceRead) (session.Workspace, error)
}

type ModelReader interface {
	ModelSettings(context.Context, model.Read) (model.Snapshot, error)
}

type ModelWriter interface {
	SetModelSettings(context.Context, model.Set) (model.Snapshot, error)
}

type PermissionReader interface {
	Permissions(context.Context, permission.Read) (permission.Snapshot, error)
}

type PermissionWriter interface {
	SetPermissions(context.Context, permission.Set) (permission.Snapshot, error)
}

type QuestionAnswerer interface {
	Answer(context.Context, question.Answer) error
}

type Registry []Adapter

func (r Registry) Find(name string) (Adapter, error) {
	for _, a := range r {
		if a.Name() == name {
			return a, nil
		}
	}
	return nil, fmt.Errorf("unknown agent %q", name)
}

func (r Registry) Scan() []Detection {
	out := make([]Detection, 0, len(r))
	for _, a := range r {
		out = append(out, a.Detect())
	}
	return out
}

// Scaffold never executes a discovered binary or touches its configuration.
type Scaffold struct{ ID, Executable, Integration string }

func (a Scaffold) Name() string { return a.ID }

func (a Scaffold) Detect() Detection {
	path, err := exec.LookPath(a.Executable)
	if err != nil {
		path = ""
	}
	return Detection{Name: a.ID, Executable: a.Executable, Found: err == nil, Path: path, Integration: a.Integration}
}

func (a Scaffold) unavailable() error { return fmt.Errorf("%s: %w", a.ID, ErrNotImplemented) }

func (a Scaffold) Install(context.Context) error { return a.unavailable() }

func (a Scaffold) Uninstall(context.Context) error { return a.unavailable() }

func (a Scaffold) Open(context.Context) (Runtime, error) { return nil, a.unavailable() }
