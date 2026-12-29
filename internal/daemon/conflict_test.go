package daemon

import (
	"context"
	"fmt"
	"testing"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/message"
	"tapit/protocol/question"
	"tapit/protocol/session"
)

func TestOnlyPreflightOrExplicitRejectionsAreDefinite(t *testing.T) {
	for _, tc := range []struct {
		body protocol.Payload
		err  error
		code string
	}{
		{&question.Answer{}, agents.ErrQuestionUnavailable, "question_unavailable"},
		{&session.Manage{Action: "delete", Confirmed: true}, agents.ErrDeletePending, "desktop_delete_pending"},
		{&session.Manage{Action: "delete"}, agents.ErrDeletePending, "rejected_or_unknown"},
		{&session.Manage{Action: "archive", Confirmed: true}, agents.ErrDeletePending, "rejected_or_unknown"},
		{&session.Manage{Action: "delete", Confirmed: true}, context.DeadlineExceeded, "rejected_or_unknown"},
		{&question.Answer{}, context.DeadlineExceeded, "rejected_or_unknown"},
		{&question.Answer{}, agents.ErrApprovalUnavailable, "rejected_or_unknown"},
		{&message.Send{}, agents.ErrTurnBusy, "turn_busy"},
		{&message.Send{}, agents.ErrPromptNotSubmitted, "prompt_not_submitted"},
		{&message.Steer{}, agents.ErrPromptNotSubmitted, "prompt_not_submitted"},
		{&message.Steer{}, agents.ErrTurnBusy, "rejected_or_unknown"},
		{&message.Steer{}, context.DeadlineExceeded, "rejected_or_unknown"},
		{&session.Continue{}, fmt.Errorf("continue: %w", agents.ErrPromptNotSubmitted), "prompt_not_submitted"},
		{&session.Start{}, agents.ErrPromptNotSubmitted, "rejected_or_unknown"},
		{&approval.Decision{}, agents.ErrPromptNotSubmitted, "rejected_or_unknown"},
		{&approval.Decision{}, fmt.Errorf("approval: %w", agents.ErrApprovalUnavailable), "approval_unavailable"},
		{&approval.Decision{}, context.DeadlineExceeded, "rejected_or_unknown"},
		{&message.Send{}, context.Canceled, "rejected_or_unknown"},
		{&message.Send{}, agents.ErrApprovalUnavailable, "rejected_or_unknown"},
		{&session.Continue{}, agents.ErrTurnBusy, "rejected_or_unknown"},
		{&session.Continue{}, agents.ErrContinuationUnavailable, "continuation_unavailable"},
		{&session.Continue{}, context.DeadlineExceeded, "rejected_or_unknown"},
		{&message.Send{}, agents.ErrContinuationUnavailable, "rejected_or_unknown"},
	} {
		v := commandFailure(tc.body, tc.err)
		if v.Accepted || v.Code != tc.code {
			t.Fatalf("%T: %#v", tc.body, v)
		}
	}
}
