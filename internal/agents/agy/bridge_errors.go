package agy

import (
	"context"
	"errors"
	"os"
	"time"
)

func callBudget(op string) time.Duration {
	switch op {
	case "message.steer":
		return 4500 * time.Millisecond
	case "start":
		// Up to five 5s host calls, a 12s agentapi send and index polling.
		return 50 * time.Second
	case "start.worktree":
		return 95 * time.Second
	case "start.preset":
		// The annotation merge and second metadata read both precede send.
		return 65 * time.Second
	case "session.manage":
		return 22 * time.Second
	case "send", "decide", "question.answer", "session.command":
		return 22 * time.Second
	default:
		return 16 * time.Second
	}
}

// LinkError contains a local code only. Never pass through host output, error
// strings, user text, private file names or argument vectors from agentapi.
type LinkError struct{ Code string }

func (e *LinkError) Unwrap() error { return ErrUnavailable }

func (e *LinkError) Error() string {
	if description, ok := failureDescriptions[e.Code]; ok {
		return "AGY: " + description
	}
	return ErrUnavailable.Error()
}

var failureDescriptions = map[string]string{
	"worktree_unverified": "worktree or environment could not be verified; check the desktop before trying again",
	"index_busy":          "desktop index temporarily locked",
	"index_unavailable":   "desktop index unavailable",
	"send_timeout":        "agentapi timed out, check the desktop before sending again",
	"send_unconfirmed":    "message delivery unconfirmed, check the desktop before sending again",
	"host_timeout":        "desktop request timed out",
	"host_unavailable":    "desktop unavailable",
	"host_rejected":       "desktop rejected the request",
	"local_io":            "local data unavailable",
	"invalid_data":        "invalid request or desktop data",
	"invalid_text":        "invalid message text",
	"model_unavailable":   "requested model or default unavailable",
	"model_changed":       "model changed during session creation",
	"project_unavailable": "project unavailable for new sessions",
	"scope_changed":       "session authorization changed",
	"session_unverified":  "could not verify the newly created desktop session",
	"preset_unverified":   "initial permission could not be verified, message not sent",
	"start_unconfirmed":   "creation unconfirmed, check the desktop before creating again",
	"internal_error":      "Link could not process the request",
	"bridge_timeout":      "Link did not confirm the operation in time",
}

func bridgeError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return errors.Join(ErrUnavailable, ctx.Err())
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return &LinkError{Code: "bridge_timeout"}
	}
	return ErrUnavailable
}
