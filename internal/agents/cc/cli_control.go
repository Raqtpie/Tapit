package cc

// The CLI has a dedicated stdio transport for native permission prompts.
// A Mod check can only narrow the command set. It never resolves a request.
// The only positive reply is to the worker that sent the matching original
// request, while that worker, turn, registration and mode are still live.

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Select tools for this authorized worker, without changing the host's
// permission mode or adding any allow/ask rules.
func (b *bridge) cliTools(p project, opt *settings) string {
	tools := []string{"AskUserQuestion"}
	if b.cfg.CLITools && !opt.Launch.Probe {
		if b.cfg.WriteRoot != "" && p.Path == b.cfg.WriteRoot {
			opt.WriteRoot = p.Path
			tools = append(tools, "Write")
		}
		if b.cfg.CommandRoot != "" && p.Path == b.cfg.CommandRoot {
			opt.CommandRoot = p.Path
			tools = append(tools, "Bash")
		}
	}
	return strings.Join(tools, ",")
}

// All state in cliControl is protected by bridge.mu. A live worker can
// have a single interactive approval. No part of a choice goes to disk.
type cliControl struct {
	check   *cliCheck
	pending *cliPending
}
type cliCheck struct {
	v  event
	at time.Time
}
type cliPending struct {
	request string
	mode    string
	version uint64
	written chan bool
	marker  os.FileInfo
	created time.Time
}

func (p *cliPending) poll(v event, a *challenge) {
	if v.Mode == nil || v.Mode.Version == nil || v.Mode.Value != p.mode || *v.Mode.Version != p.version ||
		v.Turn == nil || v.Turn.State != "running" || v.Turn.TID != a.req.TurnID || !a.live() {
		a.finish("deny")
		a.delivered = true
		return
	}
	a.renew()
}

func (b *bridge) recordCheck(v event) any {
	r := b.cli.running[v.ID]
	e := b.live(v.ID)
	if !b.cfg.CLITools || e == nil || r == nil || r.spec.Probe || !b.validChild(v) || e.current.State != "running" || e.current.TID != v.TID || !e.mode.available ||
		v.Mode == nil || v.Mode.Version == nil || v.Mode.Value != e.mode.value || *v.Mode.Version != e.mode.version ||
		v.Call == "" || len(v.Call) > 256 || len(v.CLIInput) == 0 || len(v.CLIInput) > 32768 || len(v.Content) > 16384 ||
		v.Edit || v.Old != "" || v.Review != nil || v.Read || v.WebFetch || v.OutsideSandbox || e.hasQuestion() ||
		r.control.pending != nil || !validCLIAction(v, v.CLIInput) || b.review(v.Project, v.Path, v.Content, v.Command).op == "" {
		return nil
	}
	// The engine has already made a decision. A scope check confirms the
	// registration and input only; it cannot arm a later stdio prompt.
	if v.Key == "scope" {
		return map[string]any{"call": v.Call, "scope": true}
	}
	if v.Key != "" || r.control.check != nil && time.Since(r.control.check.at) < 10*time.Second && r.control.check.v.TID == v.TID {
		return nil
	}
	switch e.mode.value {
	case "default", "acceptEdits", "plan", "auto":
	default:
		return nil
	}
	v.HostManaged = true
	r.control.check = &cliCheck{v: v, at: time.Now()}
	return map[string]string{"call": v.Call}
}

type cliPrompt struct {
	Kind    string          `json:"subtype"`
	Tool    string          `json:"tool_name"`
	Call    string          `json:"tool_use_id"`
	Agent   string          `json:"agent_id"`
	Input   json.RawMessage `json:"input"`
	Policy  bool            `json:"server_policy_ask_only"`
	Rule    string          `json:"decision_reason_rule_source"`
	Matched *struct {
		Source string `json:"source"`
		Tool   string `json:"tool_name"`
	} `json:"matched_ask_rule"`
}
type cliEnvelope struct {
	Type      string    `json:"type"`
	RequestID string    `json:"request_id"`
	Request   cliPrompt `json:"request"`
}

// The Mod may already have projected away host metadata. Only compare the
// actual tool arguments. Unknown keys must not shadow a consumed field.
func cliToolInput(raw json.RawMessage, command bool) map[string]json.RawMessage {
	extra := "append"
	keys := []string{"file_path", "content", extra}
	if command {
		extra = "extraPermission"
		keys = []string{"command", "description", "timeout", "run_in_background", "dangerouslyDisableSandbox", extra}
	}
	fields := hostHookFields(bytes.NewReader(raw), cliFrameLimit, keys...)
	if fields[extra] != nil {
		if string(fields[extra]) != "false" {
			return nil
		}
		delete(fields, extra)
	}
	for _, value := range fields {
		if string(value) == "null" {
			return nil
		}
	}
	return fields
}

func (p cliPrompt) matches(v event) bool {
	if p.Kind != "can_use_tool" || p.Agent != "" || p.Call != v.Call || p.Policy ||
		(p.Rule != "" && p.Rule != "flagSettings") ||
		(p.Matched != nil && (p.Matched.Source != "flagSettings" || p.Matched.Tool != p.Tool)) ||
		(v.Command && p.Tool != "Bash") || (!v.Command && p.Tool != "Write") {
		return false
	}
	// Compare the two independent observations including timeout and
	// optional flags. Only flat JSON inputs are valid for these tools.
	checked, prompted := cliToolInput(v.CLIInput, v.Command), cliToolInput(p.Input, v.Command)
	if checked == nil || prompted == nil ||
		!maps.EqualFunc(checked, prompted, func(a, b json.RawMessage) bool {
			// Equivalent JSON string quoting is possible across runtimes.
			if bytes.Equal(a, b) {
				return true
			}
			var left, right string
			return len(a) > 0 && len(b) > 0 && a[0] == '"' && b[0] == '"' && json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && left == right
		}) {
		return false
	}
	return validCLIAction(v, p.Input)
}

func validCLIAction(v event, raw json.RawMessage) bool {
	if cliToolInput(raw, v.Command) == nil {
		return false
	}
	if v.Command {
		var input struct {
			Command     string `json:"command"`
			Description string `json:"description"`
			Timeout     *int   `json:"timeout"`
			Background  bool   `json:"run_in_background"`
			Unsandboxed bool   `json:"dangerouslyDisableSandbox"`
		}
		return json.Unmarshal(raw, &input) == nil && input.Command == v.Content && !input.Background &&
			!input.Unsandboxed && (input.Timeout == nil || *input.Timeout > 0)
	}
	var input struct {
		Path    string  `json:"file_path"`
		Content *string `json:"content"`
	}
	return json.Unmarshal(raw, &input) == nil && input.Path == v.Path && input.Content != nil && *input.Content == v.Content
}

const cliFrameLimit = 2 << 20

// encoding/json otherwise accepts repeated fields and matches aliases by
// case. Limit this extra validation to control frames, not the entire stream.
func validCLIControlFrame(raw []byte, kind string) bool {
	frame := hostHookFields(bytes.NewReader(raw), cliFrameLimit, "type", "request_id", "request")
	if frame == nil || kind == "control_cancel_request" {
		return frame != nil
	}
	request := hostHookFields(bytes.NewReader(frame["request"]), cliFrameLimit,
		"subtype", "tool_name", "tool_use_id", "agent_id", "input", "server_policy_ask_only",
		"decision_reason_rule_source", "matched_ask_rule")
	if request == nil {
		return false
	}
	rule := request["matched_ask_rule"]
	return rule == nil || string(rule) == "null" || hostHookFields(bytes.NewReader(rule), cliFrameLimit, "source", "tool_name") != nil
}

// os/exec drains this pipe before Wait returns. Ignore progress, text and
// transcript frames. Neither the raw stream nor hook details go to a log.
type cliStream struct {
	b   *bridge
	id  string
	r   *cliRun
	buf []byte
}

func (s *cliStream) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		line, rest, found := bytes.Cut(data, []byte{'\n'})
		if len(s.buf)+len(line) > cliFrameLimit {
			s.r.cancel()
			s.buf = nil
			return n, nil
		}
		s.buf = append(s.buf, line...)
		if found {
			var frame cliEnvelope
			if json.Unmarshal(s.buf, &frame) == nil {
				switch frame.Type {
				case "control_request", "control_cancel_request":
					if !validCLIControlFrame(s.buf, frame.Type) {
						s.r.cancel()
						s.buf = nil
						return n, nil
					}
					s.handle(frame)
				}
			}
			s.buf = nil
		}
		data = rest
	}
	return n, nil
}

func (s *cliStream) handle(f cliEnvelope) {
	b, r := s.b, s.r
	u, err := uuid.Parse(f.RequestID)
	if err != nil || u.String() != f.RequestID || u.Version() != 4 {
		r.cancel()
		return
	}
	b.mu.Lock()
	if b.cli.running[s.id] != r || r.closed || b.stopped {
		b.mu.Unlock()
		return
	}
	e := b.live(s.id)
	if f.Type == "control_cancel_request" {
		if p := r.control.pending; p != nil && p.request == f.RequestID {
			if p.marker == nil {
				r.control.pending = nil // cancelled while the marker was being created
			} else if e != nil && e.ask != nil && e.ask.control == p {
				e.reject()
			}
		}
		b.mu.Unlock()
		return
	}
	// AskUserQuestion belongs to the existing Mod's live question handler.
	// Its answer (or a native interruption) cancels the waiting stdio call.
	if f.Request.Kind == "can_use_tool" && f.Request.Tool == "AskUserQuestion" && f.Request.Agent == "" && f.Request.Call != "" && e != nil && e.current.State == "running" {
		tid := e.current.TID
		b.mu.Unlock()
		go s.checkQuestion(tid, f)
		return
	}
	check := r.control.check
	r.control.check = nil
	if e == nil || check == nil || time.Since(check.at) >= 10*time.Second || r.control.pending != nil ||
		e.hasQuestion() || !e.mode.available || e.mode.value != check.v.Mode.Value || e.mode.version != *check.v.Mode.Version ||
		!b.validChild(check.v) {
		b.mu.Unlock()
		r.queueDenial(f.RequestID)
		return
	}
	// Reserve only this worker while the directory lock may block. Keep the
	// card invisible until the marker and the original binding are confirmed.
	p := &cliPending{request: f.RequestID, mode: e.mode.value, version: e.mode.version, written: make(chan bool, 1), created: time.Now()}
	epoch, generation := e.startEpoch, e.reviewGeneration
	r.control.pending = p
	b.mu.Unlock()
	var marker os.FileInfo
	var markerErr error
	if f.Request.matches(check.v) {
		marker, markerErr = b.cliMarker(s.id, true)
	}
	b.mu.Lock()
	var a *challenge
	if markerErr == nil && marker != nil && s.current(e, p, check.v.TID) && e.startEpoch == epoch && e.reviewGeneration == generation {
		a = b.challengeLocked(check.v)
	}
	if a == nil || !s.current(e, p, check.v.TID) || e.ask != a {
		if a != nil && e.ask == a {
			e.reject()
		}
		if r.control.pending == p {
			r.control.pending = nil
		}
		active := !b.stopped && b.cli.running[s.id] == r && !r.closed
		b.mu.Unlock()
		if active {
			if marker != nil {
				b.removeCLIMarker(s.id, marker)
			}
			r.queueDenial(f.RequestID)
		}
		return
	}
	p.marker = marker
	a.control = p
	b.mu.Unlock()
	go s.resolve(f, a, p)
}

// Called under bridge.mu, including after every unlock for filesystem I/O.
func (s *cliStream) current(e *engine, p *cliPending, tid string) bool {
	return e != nil && s.b.cli.running[s.id] == s.r && s.r.control.pending == p &&
		s.b.live(s.id) == e && e.sid == s.r.spec.Session && e.project == s.r.project &&
		e.current.TID == tid && e.current.State == "running" && !e.hasQuestion() &&
		e.mode.available && e.mode.value == p.mode && e.mode.version == p.version
}

// Only the Mod may answer a question. An unsupported question must not
// leave a headless CLI stuck forever. The timer bounds publication, not
// the time the user has to answer an already published question.
func (s *cliStream) checkQuestion(tid string, f cliEnvelope) {
	select {
	case <-s.r.done:
		return
	case <-time.After(4 * time.Second):
	}
	b := s.b
	b.mu.Lock()
	e := b.live(s.id)
	unsupported := b.cli.running[s.id] == s.r && e != nil && e.current.TID == tid && e.current.State == "running" &&
		(e.question == nil || e.question.req.CallID != f.Request.Call)
	b.mu.Unlock()
	if unsupported {
		s.r.respond(f, false)
	}
}

func (s *cliStream) resolve(f cliEnvelope, a *challenge, p *cliPending) {
	b, r := s.b, s.r
	select {
	case <-a.done:
	case <-r.done:
		p.written <- false
		return
	}
	b.mu.Lock()
	if b.stopped || b.cli.running[s.id] != r {
		b.mu.Unlock()
		p.written <- false
		return
	}
	e := b.live(s.id)
	choice, tid, project := a.choice, a.req.TurnID, r.project
	bound := r.control.pending == p && b.isCLIBound(s.id)
	valid := bound && s.current(e, p, tid) && e.ask == a && a.live() && !a.delivered
	b.mu.Unlock()
	// Consume before any positive response. On shutdown the disconnected
	// worker cannot acknowledge a decision, so leave recovery to the next one.
	removed := bound && b.removeCLIMarker(s.id, p.marker)
	valid = valid && removed && (choice == "deny" || choice == "once" && b.unchanged(a, project))
	b.mu.Lock()
	valid = valid && s.current(e, p, tid) && e.ask == a && a.live() && !a.delivered && a.choice == choice
	if r.control.pending == p {
		r.control.pending = nil
	}
	active := !b.stopped && b.cli.running[s.id] == r && !r.closed
	a.delivered = true
	b.mu.Unlock()
	written := active && r.respond(f, valid && choice == "once")
	p.written <- written && valid
}

// A worker may fill stdout before reading any replies. Keep draining it
// while a single sender writes denials. Queue only request IDs, never tool
// inputs. A wedged peer cannot cause an unbounded backlog of goroutines.
func (r *cliRun) queueDenial(id string) {
	r.denyOnce.Do(func() {
		r.denials = make(chan string, 64)
		go func() {
			for {
				select {
				case <-r.done:
					return
				case id := <-r.denials:
					if !r.respond(cliEnvelope{RequestID: id}, false) {
						return
					}
				}
			}
		}()
	})
	select {
	case <-r.done:
	case r.denials <- id:
	default:
		r.cancel()
	}
}

func (r *cliRun) respond(f cliEnvelope, allow bool) bool {
	result := map[string]any{"behavior": "deny", "message": "No one-time approval from Tapit."}
	if allow {
		result = map[string]any{"behavior": "allow", "updatedInput": f.Request.Input}
	}
	response := map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": f.RequestID, "response": result}}
	raw, err := json.Marshal(response)
	if err != nil {
		r.cancel()
		return false
	}
	_, err = r.writeInput(context.Background(), append(raw, '\n'))
	return err == nil
}
