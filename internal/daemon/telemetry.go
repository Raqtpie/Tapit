package daemon

import (
	"cmp"
	"slices"
	"unicode/utf8"

	"tapit/internal/agents/stepdetail"
	"tapit/protocol"
)

// Each read is a complete snapshot. Some adapters collect revisions as events,
// others already return a compacted page. Do not mutate the adapter's storage.
func stepSnapshot(q protocol.StepsRead, r protocol.SessionSteps) (protocol.SessionSteps, bool) {
	if r.SessionID != q.SessionID || r.TurnID != q.TurnID || r.Steps == nil {
		return protocol.SessionSteps{}, false
	}
	// A malformed or oversized optional detail must never take down the
	// timeline. Repeat the adapter's check before anything leaves this host.
	r.Steps = stepdetail.Bound(r.Steps)
	if r.Valid() {
		return r, true
	}
	latest := make(map[string]protocol.TurnStep)
	for _, step := range r.Steps {
		if len(step.Summary) > protocol.MaxStepSummaryBytes {
			end := protocol.MaxStepSummaryBytes
			for end > 0 && !utf8.RuneStart(step.Summary[end]) {
				end--
			}
			step.Summary = step.Summary[:end]
		}
		if step.SessionID != q.SessionID || step.TurnID != q.TurnID || !step.Valid() {
			return protocol.SessionSteps{}, false
		}
		if prior, exists := latest[step.StepID]; exists {
			if prior.Sequence == step.Sequence {
				return protocol.SessionSteps{}, false
			}
			if prior.Sequence > step.Sequence {
				continue
			}
		}
		latest[step.StepID] = step
	}
	r.Steps = make([]protocol.TurnStep, 0, len(latest))
	for _, step := range latest {
		r.Steps = append(r.Steps, step)
	}
	slices.SortFunc(r.Steps, func(a, b protocol.TurnStep) int { return cmp.Compare(a.Sequence, b.Sequence) })
	if len(r.Steps) > protocol.MaxTurnSteps {
		r.Steps = r.Steps[len(r.Steps)-protocol.MaxTurnSteps:]
	}
	return r, r.Valid()
}
