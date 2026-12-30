package daemon

import (
	"context"
	"errors"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/model"
	"tapit/protocol/permission"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func (c agentCall) commandReply(ctx context.Context) protocol.Payload {
	a, f, name := c.agent, c.frame, c.frame.Agent
	denied := session.Result{Code: "not_available"}
	duplicate := session.Result{Code: "duplicate_or_revoked"}
	switch v := f.Body.(type) {
	case *session.RunCommand:
		handler, ok := a.(agents.CommandHandler)
		if !ok || !hasCapability(a, "session.commands") {
			return denied
		}
		if !c.claim(ctx) {
			return duplicate
		}
		res, err := handler.RunCommand(ctx, *v)
		if err == nil && res.SessionID == v.SessionID && res.Project == v.Project && res.ID == v.ID && res.Valid() {
			return res
		}
		return failedReceipt(v)
	case *model.Set:
		setter, ok := a.(agents.ModelWriter)
		if !ok {
			return denied
		}
		if !c.claim(ctx) {
			return duplicate
		}
		res, e := setter.SetModelSettings(ctx, *v)
		if e == nil && res.SessionID == v.SessionID && res.Valid() && res.Model == v.Model && (v.Effort == "" || res.Effort == v.Effort) &&
			(v.Fast == nil || res.Fast != nil && *v.Fast == *res.Fast) {
			return res
		}
		if errors.Is(e, agents.ErrDesktopConfirmation) {
			return session.Result{Code: "desktop_confirmation"}
		}
		return session.Result{Code: "model_unconfirmed"}
	case *permission.Set:
		setter, ok := a.(agents.PermissionWriter)
		if !ok || (v.ResetToDefault || v.IncludeOrigin) && name != "agy" {
			return denied
		}
		q := *v
		q.Reader = planExitReader(a, name, c.link, q.IncludePlanExit)
		if q.IncludePlanExit && q.Reader == "" {
			return denied
		}
		if !c.claim(ctx) {
			return duplicate
		}
		res, err := setter.SetPermissions(ctx, q)
		if err == nil && res.SessionID == q.SessionID && res.Valid() && permissionModeMatches(q, res.Mode) {
			return permissionReply(res, q.IncludePlanExit)
		}
		if errors.Is(err, agents.ErrDesktopConfirmation) {
			return session.Result{Code: "desktop_confirmation"}
		}
		return session.Result{Code: "permission_unconfirmed"}
	case *message.Send, *message.Steer:
		// Consume uploads once, just before dispatch. Never convert a stale
		// turn-bound steer into a normal send.
		var sid, text string
		var ids, images []string
		var submit func(string, []string) error
		switch msg := v.(type) {
		case *message.Steer:
			steering, ok := a.(agents.TurnSteerer)
			if !ok || !hasCapability(a, "message.steer") || len(msg.LocalImages) != 0 {
				return denied
			}
			sid, text, ids = msg.SessionID, msg.Text, msg.Attachments
			submit = func(prompt string, images []string) error {
				q := *msg
				q.Attachments, q.Text, q.LocalImages = nil, prompt, images
				return steering.Steer(ctx, q)
			}
		case *message.Send:
			if msg.Suggestion != "" && name != "cc" || len(msg.LocalImages) != 0 {
				return denied
			}
			sid, text, ids = msg.SessionID, msg.Text, msg.Attachments
			submit = func(prompt string, images []string) error {
				q := *msg
				q.Attachments, q.Text, q.LocalImages = nil, prompt, images
				return a.Send(ctx, q)
			}
		}
		var files uploadBatch
		if len(ids) != 0 {
			if !uploadAgent(name) || !hasCapability(a, "message.send") {
				return denied
			}
			files = f.uploads.take(ctx, name, sid, "", ids, text)
			if files == nil {
				return denied
			}
			text, images = files.prompt(name, text)
		}
		if !c.claim(ctx) {
			files.discard()
			return duplicate
		}
		if err := submit(text, images); err != nil {
			if errors.Is(err, agents.ErrTurnBusy) || errors.Is(err, agents.ErrPromptNotSubmitted) {
				files.discard()
			} else {
				files.retain(name, "")
			}
			return commandFailure(f.Body, err)
		}
		files.retain(name, sid)
		return session.Result{Accepted: true, Code: "submitted"}
	case *approval.Decision:
		if !approvalChoiceEnabled(a, name, v.Choice) {
			return denied
		}
		return c.run(ctx, func() error { return a.Decide(ctx, *v) })
	case *question.Answer:
		if handler, ok := a.(agents.QuestionAnswerer); ok {
			return c.run(ctx, func() error { return handler.Answer(ctx, *v) })
		}
	}
	return denied
}

func permissionModeMatches(q permission.Set, mode string) bool {
	if mode == q.Mode {
		return true
	}
	// Only explicit confirmation can return the mode restored by Desktop.
	if q.PlanExit == "confirm" {
		switch mode {
		case "default", "acceptEdits", "auto", "dontAsk", "bypassPermissions":
			return true
		}
	}
	return false
}

func commandFailure(body protocol.Payload, err error) session.Result {
	switch v := body.(type) {
	case *session.Manage:
		if v.Action == "delete" && v.Confirmed && errors.Is(err, agents.ErrDeletePending) {
			return session.Result{Code: "desktop_delete_pending"}
		}
	case *message.Send, *session.Continue, *message.Steer:
		if _, send := body.(*message.Send); send && errors.Is(err, agents.ErrTurnBusy) {
			return session.Result{Code: "turn_busy"}
		}
		if _, resume := body.(*session.Continue); resume && errors.Is(err, agents.ErrContinuationUnavailable) {
			return session.Result{Code: "continuation_unavailable"}
		}
		if errors.Is(err, agents.ErrPromptNotSubmitted) {
			return session.Result{Code: "prompt_not_submitted"}
		}
	case *question.Answer:
		if errors.Is(err, agents.ErrQuestionUnavailable) {
			return session.Result{Code: "question_unavailable"}
		}
	case *approval.Decision:
		if errors.Is(err, agents.ErrApprovalUnavailable) {
			return session.Result{Code: "approval_unavailable"}
		}
	}
	return session.Result{Code: "rejected_or_unknown"}
}
