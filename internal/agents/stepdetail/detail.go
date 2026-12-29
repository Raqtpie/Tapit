// Package stepdetail bounds optional excerpts of public tool events. It
// never reads files, evaluates commands or extracts text from raw arguments.
package stepdetail

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"tapit/internal/display"
	"tapit/protocol"
)

func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return strings.Clone(strings.TrimSuffix(s[:limit], "\r"))
}

func clearDetail(s protocol.TurnStep) protocol.TurnStep {
	s.Command, s.Output, s.Truncated = "", "", false
	return s
}

// Sanitize accepts only a public command or an observed result excerpt.
func Sanitize(s protocol.TurnStep) protocol.TurnStep {
	return sanitizeDetail(sanitizeSummary(s))
}

func sanitizeSummary(s protocol.TurnStep) protocol.TurnStep {
	if s.Summary != "" && !display.SafeText(s.Summary) {
		s.Summary = ""
		return clearDetail(s)
	}
	return s
}

func sanitizeDetail(s protocol.TurnStep) protocol.TurnStep {
	if s.Type != "tool" || s.Command == "" && s.Output == "" {
		return clearDetail(s)
	}
	switch s.Tool {
	case "command":
		if s.Command != "" {
			raw := s.Command
			s.Command = display.Command(raw)
			if s.Command == "" {
				if s.Summary == "" {
					s.Summary = SetupAction(raw)
				}
				return clearDetail(s)
			}
		}
	case "read":
		path, ok := protocol.StepReadPath(s.Summary)
		if !ok || !display.SafePath(path) {
			s.Summary = ""
			return clearDetail(s)
		}
		if s.Command != "" || len(s.Summary) > protocol.MaxStepSummaryBytes || display.BinaryPath(path) {
			return clearDetail(s)
		}
	default:
		return clearDetail(s)
	}
	if s.Output != "" {
		s.Output = display.Output(s.Output)
		if strings.TrimSpace(s.Output) == "" {
			s.Output, s.Truncated = "", false
		}
	}
	if len(s.Command) > protocol.MaxStepCommandBytes {
		s.Command, s.Truncated = cut(s.Command, protocol.MaxStepCommandBytes), true
		if display.Command(s.Command) == "" {
			return clearDetail(s)
		}
	}
	if len(s.Output) > protocol.MaxStepOutputBytes {
		s.Output, s.Truncated = cut(s.Output, protocol.MaxStepOutputBytes), true
		if strings.TrimSpace(s.Output) == "" {
			s.Output, s.Truncated = "", false
		}
	}
	if s.Command == "" && s.Output == "" {
		return clearDetail(s)
	}
	return s
}

// A page may already be close to the frame limit because the host supplied
// long IDs or heavily escaped summaries. Reserve space for those first.
func detailBudget(steps []protocol.TurnStep) int {
	const envelope = 2048 // two escaped 128-byte frame IDs and fixed keys
	estimate := envelope + 128 + 6*(len(steps[0].SessionID)+len(steps[0].TurnID))
	for _, s := range steps {
		estimate += 256 + 6*(len(s.SessionID)+len(s.TurnID)+len(s.StepID)+len(s.Summary))
	}
	if estimate+protocol.MaxStepDetailBytes <= protocol.MaxBytes {
		return protocol.MaxStepDetailBytes
	}
	base := slices.Clone(steps)
	for i := range base {
		base[i] = clearDetail(base[i])
	}
	raw, _ := json.Marshal(protocol.SessionSteps{SessionID: base[0].SessionID, TurnID: base[0].TurnID, Steps: base})
	return min(protocol.MaxStepDetailBytes, max(0, protocol.MaxBytes-envelope-len(raw)))
}

// Bound returns a copy retaining the most recent details first.
func Bound(steps []protocol.TurnStep) []protocol.TurnStep {
	if steps == nil {
		return nil
	}
	out := make([]protocol.TurnStep, 0, len(steps))
	var indices []int
	for _, step := range steps {
		s := sanitizeSummary(step)
		if s.Type == "summary" && s.Summary == "" && step.Summary != "" {
			continue
		}
		if s.DurationMS != nil {
			s.DurationMS = new(*s.DurationMS)
		}
		if s.Command != "" || s.Output != "" || s.Truncated {
			indices = append(indices, len(out))
		}
		out = append(out, s)
	}
	if len(indices) == 0 {
		return out
	}
	slices.SortStableFunc(indices, func(i, j int) int { return cmp.Compare(out[j].Sequence, out[i].Sequence) })
	left := detailBudget(out)
	for _, i := range indices {
		if left < len(`,"output":"x"`) {
			out[i] = clearDetail(out[i])
			continue
		}
		s := sanitizeDetail(out[i])
		size := s.DetailBytes()
		if size > left {
			s = fit(s, left)
			size = s.DetailBytes()
		}
		out[i] = s
		left -= size
	}
	return out
}

// HTML escaping may take six bytes per source byte. Keep a UTF-8 prefix of
// actual output if it fits, never invent missing lines or split a command.
func fit(s protocol.TurnStep, left int) protocol.TurnStep {
	output := s.Output
	s.Output, s.Truncated = "", true
	if s.DetailBytes() > left || output == "" {
		return clearDetail(s)
	}
	lo, hi := 0, len(output)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		s.Output = cut(output, mid)
		if s.DetailBytes() <= left {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	s.Output = cut(output, lo)
	return Sanitize(s)
}
