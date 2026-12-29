package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"unicode/utf8"

	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
	"tapit/protocol/textsafe"
)

const MaxBytes = 256 << 10

var ErrInvalid = errors.New("invalid Tapit control frame")

type Payload interface {
	Kind() string
	Valid() bool
}
type Frame struct {
	Agent   string
	ID      string
	ReplyTo string
	Seq     int64
	Body    Payload
}
type wire struct {
	Version int             `json:"v"`
	Agent   string          `json:"agent,omitempty"`
	ID      string          `json:"id"`
	ReplyTo string          `json:"reply_to,omitempty"`
	Seq     int64           `json:"seq,omitempty"`
	Type    string          `json:"type"`
	Body    json.RawMessage `json:"body"`
}

func id(s string) bool { return label(s, MaxBytes) }
func label(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && strings.TrimSpace(s) == s &&
		!strings.ContainsFunc(s, textsafe.Unsafe) && !strings.ContainsAny(s, "\u2028\u2029")
}
func text(s string) bool {
	return len(s) <= MaxBytes && utf8.ValidString(s) && !strings.ContainsFunc(s, textsafe.UnsafeMultiline)
}

func payload(kind string) Payload {
	switch kind {
	case "device.hello":
		return new(DeviceHello)
	case "device.snapshot":
		return new(DeviceSnapshot)
	case "session.read":
		return new(SessionRead)
	case "session.read.result":
		return new(ReadResult)
	case "session.list":
		return new(SessionList)
	case "session.history":
		return new(SessionHistory)
	case "session.snapshot":
		return new(session.Snapshot)
	case "session.page":
		return new(session.Page)
	case "session.start":
		return new(session.Start)
	case "session.manage":
		return new(session.Manage)
	case "session.task":
		return new(session.Task)
	case "session.panel.read":
		return new(session.PanelRead)
	case "session.panel":
		return new(session.Panel)
	case "session.commands.read":
		return new(session.CommandsRead)
	case "session.commands":
		return new(session.Commands)
	case "session.command":
		return new(session.RunCommand)
	case "session.command.result":
		return new(session.CommandResult)
	case "session.predict":
		return new(session.Predict)
	case "session.prediction":
		return new(session.Prediction)
	case "session.workspace.read":
		return new(session.WorkspaceRead)
	case "session.workspace":
		return new(session.Workspace)
	case "session.continue":
		return new(session.Continue)
	case "session.stop.preview":
		return new(session.PreviewStop)
	case "session.stop.target":
		return new(session.StopTarget)
	case "session.stop":
		return new(session.Stop)
	case "session.result":
		return new(session.Result)
	case "approval.request":
		return new(ApprovalRequest)
	case "approval.decision":
		return new(ApprovalDecision)
	case "model.read":
		return new(model.Read)
	case "model.set":
		return new(model.Set)
	case "model.snapshot":
		return new(model.Snapshot)
	case "permission.read":
		return new(PermissionRead)
	case "permission.set":
		return new(PermissionSet)
	case "permission.snapshot":
		return new(permission.Snapshot)
	case "message.steer":
		return new(message.Steer)
	case "message.send":
		return new(message.Send)
	case "question.answer":
		return new(question.Answer)
	case "turn.step":
		return new(TurnStep)
	case "session.steps.read":
		return new(StepsRead)
	case "session.steps":
		return new(SessionSteps)
	case "session.changes.read":
		return new(ChangesRead)
	case "session.changes":
		return new(SessionChanges)
	case "session.context.read":
		return new(ContextRead)
	case "session.context":
		return new(SessionContext)
	case "session.file.read":
		return new(session.FileRead)
	case "session.file.block":
		return new(session.FileBlock)
	case "session.file.stream":
		return new(session.FileStream)
	case "session.file.stream.head":
		return new(session.FileStreamHead)
	case "attachment.begin":
		return new(AttachmentBegin)
	case "attachment.chunk":
		return new(AttachmentChunk)
	case "attachment.cancel":
		return new(AttachmentCancel)
	case "device.push.resolve":
		return new(PushResolve)
	case "device.push.target":
		return new(PushTarget)
	case "device.push.register":
		return new(PushRegister)
	case "device.push.unregister":
		return new(PushUnregister)
	}
	return nil
}

func (w wire) valid() bool {
	if w.Version != Version || !label(w.ID, 128) || w.Seq < 0 || w.ReplyTo != "" && !label(w.ReplyTo, 128) {
		return false
	}
	if w.Agent == "" {
		return true
	}
	if w.ReplyTo != "" || !id(w.Agent) {
		return false
	}
	switch w.Type {
	case "session.list", "session.start", "device.hello", "device.snapshot", "device.push.register", "device.push.unregister", "device.push.resolve", "device.push.target":
		return false
	}
	return true
}

func (w wire) routed(p Payload) bool {
	switch v := p.(type) {
	case *PushResolve, PushResolve, *PushRegister, PushRegister, *PushUnregister, PushUnregister:
		return w.ReplyTo == "" && w.Agent == ""
	case *PushTarget, PushTarget:
		return w.ReplyTo != "" && w.Agent == ""
	case *session.Task, session.Task:
		return w.Agent == "cc" && w.ReplyTo == ""
	case *session.WorkspaceRead:
		return w.routed(*v)
	case session.WorkspaceRead:
		return w.Agent != "" && w.Agent == v.Agent && w.ReplyTo == ""
	case *session.Manage, session.Manage, *session.FileStream, session.FileStream,
		*session.PanelRead, session.PanelRead, *session.CommandsRead, session.CommandsRead,
		*session.RunCommand, session.RunCommand, *session.Predict, session.Predict,
		*AttachmentBegin, AttachmentBegin, *AttachmentChunk, AttachmentChunk, *AttachmentCancel, AttachmentCancel:
		return w.Agent != "" && w.ReplyTo == ""
	case *session.FileStreamHead, session.FileStreamHead, *session.Panel, session.Panel,
		*session.Commands, session.Commands, *session.CommandResult, session.CommandResult,
		*session.Prediction, session.Prediction, *session.Workspace, session.Workspace:
		return w.ReplyTo != "" && w.Agent == ""
	case *message.Steer:
		return w.routed(*v)
	case message.Steer:
		return len(v.LocalImages) == 0 && (len(v.Attachments) == 0 || w.Agent != "" && w.ReplyTo == "")
	case *message.Send:
		return w.routed(*v)
	case message.Send:
		return len(v.LocalImages) == 0 && (len(v.Attachments) == 0 || w.Agent != "" && w.ReplyTo == "")
	case *session.Start:
		return w.routed(*v)
	case session.Start:
		return len(v.LocalImages) == 0 && (len(v.Attachments) == 0 && v.Worktree == nil || w.ReplyTo == "")
	case *SessionRead:
		return !v.Follow || w.Agent != "" && w.ReplyTo == ""
	case SessionRead:
		return !v.Follow || w.Agent != "" && w.ReplyTo == ""
	case *ReadResult:
		return !v.More || w.ReplyTo != ""
	case ReadResult:
		return !v.More || w.ReplyTo != ""
	}
	return true
}

// Encode only accepts the registered wire type, never an internal view.
func (f Frame) Encode() ([]byte, error) {
	if !present(f.Body) {
		return nil, ErrInvalid
	}
	w := wire{Version: Version, Agent: f.Agent, ID: f.ID, ReplyTo: f.ReplyTo, Seq: f.Seq, Type: f.Body.Kind()}
	dst := payload(w.Type)
	if !w.valid() || !w.routed(f.Body) || dst == nil || !f.Body.Valid() {
		return nil, ErrInvalid
	}
	t := reflect.TypeOf(f.Body)
	if t != reflect.TypeOf(dst) && t != reflect.TypeOf(dst).Elem() {
		return nil, ErrInvalid
	}
	body, err := json.Marshal(f.Body)
	if err != nil || len(body) > MaxBytes {
		return nil, ErrInvalid
	}
	w.Body = body
	data, err := json.Marshal(w)
	if err != nil || len(data) > MaxBytes {
		return nil, ErrInvalid
	}
	return data, nil
}

func present(p Payload) bool {
	return p != nil && (reflect.ValueOf(p).Kind() != reflect.Pointer || !reflect.ValueOf(p).IsNil())
}

// Reject duplicated names (including escapes and case variants) before Go's
// field matching can merge two selections. No raw payload in errors.
func unique(d *json.Decoder, depth int) bool {
	return scanValue(d, depth, false)
}

func scanValue(d *json.Decoder, depth int, nullable bool) bool {
	if depth > 32 {
		return false
	}
	t, err := d.Token()
	if err != nil {
		return false
	}
	if t == nil {
		return nullable
	}
	opening, ok := t.(json.Delim)
	if !ok {
		return true
	}
	seen := map[string]bool{}
	for d.More() {
		allowNull := false
		if opening == '{' {
			k, err := d.Token()
			name, ok := k.(string)
			if err != nil || !ok || !token(strings.ReplaceAll(name, "_", "-")) || seen[name] {
				return false
			}
			seen[name] = true
			// The shared model catalog encodes an absent choice list as null.
			allowNull = name == "efforts"
		}
		if !scanValue(d, depth+1, allowNull) {
			return false
		}
	}
	_, err = d.Token()
	return err == nil
}
func strict(raw []byte, dst any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF
}
func Decode(data []byte) (Frame, error) {
	var w wire
	if len(data) > MaxBytes || !utf8.Valid(data) || !unique(json.NewDecoder(bytes.NewReader(data)), 0) ||
		!strict(data, &w) || !w.valid() {
		return Frame{}, ErrInvalid
	}
	p := payload(w.Type)
	if p == nil || !strict(w.Body, p) || !p.Valid() || !w.routed(p) {
		return Frame{}, ErrInvalid
	}
	return Frame{ID: w.ID, Agent: w.Agent, ReplyTo: w.ReplyTo, Seq: w.Seq, Body: p}, nil
}
